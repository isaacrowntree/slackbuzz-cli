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

func downloadServer(t *testing.T, h http.HandlerFunc) (*Client, string) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewWithHTTP("xoxp-test", srv.Client()), srv.URL + "/files-pri/T1-F1/download/report.pdf"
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
