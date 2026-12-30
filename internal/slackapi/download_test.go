package slackapi

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testFileURL = "https://files.slack.com/files-pri/T1-F1/download/report.pdf"

// handlerTransport answers every request, whatever its host, from a handler.
type handlerTransport http.HandlerFunc

func (h handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	h(rec, r)
	resp := rec.Result()
	resp.Request = r
	return resp, nil
}

func downloadServer(t *testing.T, h http.HandlerFunc) (*Client, string) {
	t.Helper()
	return NewWithHTTP("xoxp-test", &http.Client{Transport: handlerTransport(h)}), testFileURL
}

// The token must never reach a host that isn't Slack.
func TestDownloadFile_RefusesNonSlackURLs(t *testing.T) {
	c, _ := downloadServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request sent to %s", r.URL)
	})
	for _, u := range []string{
		"https://docs.google.com/document/d/1",
		"http://files.slack.com/files-pri/T1-F1/a.pdf",
		"https://files.slack.com.evil.example/a.pdf",
		"https://evilslack.com/a.pdf",
		"https://files.slack.com@evil.example/a.pdf",
	} {
		_, err := DownloadFile(context.Background(), c, u, &bytes.Buffer{})
		assert.ErrorIs(t, err, ErrNotSlackHosted, u)
	}
}

func TestDownloadFile_RedirectOffSlackDropsToken(t *testing.T) {
	for _, to := range []string{"https://cdn.example/f", "http://files.slack.com/f"} {
		c, u := downloadServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.String() == testFileURL {
				http.Redirect(w, r, to, http.StatusFound)
				return
			}
			assert.Empty(t, r.Header.Get("Authorization"), "token sent to %s", r.URL)
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("ok"))
		})
		var buf bytes.Buffer
		_, err := DownloadFile(context.Background(), c, u, &buf)
		require.NoError(t, err)
		assert.Equal(t, "ok", buf.String())
	}
}

func TestDownloadFile_RedirectWithinSlackKeepsToken(t *testing.T) {
	c, u := downloadServer(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer xoxp-test", r.Header.Get("Authorization"), "to %s", r.URL)
		if r.URL.Host == "files.slack.com" {
			http.Redirect(w, r, "https://files-origin.slack.com/f", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("ok"))
	})
	var buf bytes.Buffer
	_, err := DownloadFile(context.Background(), c, u, &buf)
	require.NoError(t, err)
	assert.Equal(t, "ok", buf.String())
}

// What files.slack.com does with a bad token as of December 2026.
func TestDownloadFile_ACLFailRedirectIsAuthError(t *testing.T) {
	c, u := downloadServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host == "files.slack.com" {
			w.Header().Set("X-Slack-Meta", "?;acl_fail")
			http.Redirect(w, r, "https://files-origin.slack.com/f", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	var buf bytes.Buffer
	_, err := DownloadFile(context.Background(), c, u, &buf)
	assert.ErrorIs(t, err, ErrDownloadAuth)
	assert.Zero(t, buf.Len())
}

func TestDownloadFile_SharedHTMLFile(t *testing.T) {
	c, u := downloadServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Content-Disposition", `attachment; filename="page.html"`)
		_, _ = w.Write([]byte("<h1>mine</h1>"))
	})
	var buf bytes.Buffer
	_, err := DownloadFile(context.Background(), c, u, &buf)
	require.NoError(t, err)
	assert.Equal(t, "<h1>mine</h1>", buf.String())
}

func TestDownloadFile_StreamsWithBearerToken(t *testing.T) {
	c, u := downloadServer(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer xoxp-test", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF-1.7 body"))
	})
	var buf bytes.Buffer
	n, err := DownloadFile(context.Background(), c, u, &buf)
	require.NoError(t, err)
	assert.Equal(t, int64(13), n)
	assert.Equal(t, "%PDF-1.7 body", buf.String())
}

func TestDownloadFile_SignInPageIsAuthError(t *testing.T) {
	c, u := downloadServer(t, func(w http.ResponseWriter, r *http.Request) {
		// files.slack.com serves its sign-in page with a 200 on a bad token.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!DOCTYPE html><title>Slack</title>"))
	})
	var buf bytes.Buffer
	_, err := DownloadFile(context.Background(), c, u, &buf)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrDownloadAuth))
	assert.Zero(t, buf.Len(), "the sign-in page must not be written")
}

func TestDownloadFile_StatusErrors(t *testing.T) {
	for _, tc := range []struct {
		status int
		auth   bool
	}{{http.StatusForbidden, true}, {http.StatusUnauthorized, true}, {http.StatusNotFound, false}} {
		c, u := downloadServer(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
		})
		var buf bytes.Buffer
		_, err := DownloadFile(context.Background(), c, u, &buf)
		require.Error(t, err, "status %d", tc.status)
		assert.Equal(t, tc.auth, errors.Is(err, ErrDownloadAuth), "status %d", tc.status)
		assert.Zero(t, buf.Len())
	}
}

func TestDownloadFile_EmptyURL(t *testing.T) {
	_, err := DownloadFile(context.Background(), New("x"), "", &bytes.Buffer{})
	require.Error(t, err)
}
