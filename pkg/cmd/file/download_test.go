package file

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/isaacrowntree/slackbuzz-cli/internal/api"
	"github.com/isaacrowntree/slackbuzz-cli/internal/slackapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseDownloadTarget(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want downloadTarget
	}{
		{"F0CL61CBC11", downloadTarget{fileID: "F0CL61CBC11"}},
		{"https://geozone.slack.com/files/U018Y0Y9HSN/F0CL61CBC11/report.pdf", downloadTarget{fileID: "F0CL61CBC11"}},
		{"https://files.slack.com/files-pri/T0CPKU0VA-F0CL61CBC11/download/report.pdf", downloadTarget{fileID: "F0CL61CBC11"}},
		{"https://slack-files.com/T0CPKU0VA-F0CL61CBC11-2d4f7cf92d", downloadTarget{fileID: "F0CL61CBC11"}},
		{"https://geozone.slack.com/archives/D01MB5GCKDW/p1795473494076229", downloadTarget{channel: "D01MB5GCKDW", ts: "1795473494.076229"}},
		{"https://x.slack.com/archives/C012345/p1706000000000100?thread_ts=1706000000.000000&cid=C012345",
			downloadTarget{channel: "C012345", ts: "1706000000.000100", threadTS: "1706000000.000000"}},
	} {
		got, err := parseDownloadTarget(tc.in)
		require.NoError(t, err, tc.in)
		assert.Equal(t, tc.want, got, tc.in)
	}
	for _, bad := range []string{"report.pdf", "https://example.com/nothing", "F12"} {
		_, err := parseDownloadTarget(bad)
		assert.Error(t, err, bad)
	}
}

func TestSafeName(t *testing.T) {
	assert.Equal(t, "a_b.pdf", safeName("a/b.pdf", "F1"))
	assert.Equal(t, "_.._etc_passwd", safeName("../../etc/passwd", "F1"))
	assert.NotContains(t, safeName("../../etc/passwd", "F1"), "/")
	assert.Equal(t, "C_report.pdf", safeName("C:report.pdf", "F1"))
	assert.Equal(t, "F1", safeName("", "F1"))
	assert.Equal(t, "F1", safeName("..", "F1"))
}

type roundTrip func(*http.Request) *http.Response

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }

// fakeSlack serves files.info, conversations.history (one message carrying
// msgFiles) and file bodies, which are "body of <ID>".
func fakeSlack(t *testing.T, files map[string]map[string]any, msgFiles ...map[string]any) *api.Client {
	t.Helper()
	rt := roundTrip(func(r *http.Request) *http.Response {
		rec := httptest.NewRecorder()
		reply := func(v map[string]any) { _ = json.NewEncoder(rec).Encode(v) }
		switch {
		case r.URL.Path == "/api/files.info":
			_ = r.ParseForm()
			if f, ok := files[r.Form.Get("file")]; ok {
				reply(map[string]any{"ok": true, "file": f})
			} else {
				reply(map[string]any{"ok": false, "error": "file_not_found"})
			}
		case r.URL.Path == "/api/conversations.history":
			reply(map[string]any{"ok": true, "messages": []any{map[string]any{"ts": "1.000001", "files": msgFiles}}})
		case r.URL.Path == "/broken":
			rec.WriteHeader(http.StatusInternalServerError)
		case r.URL.Host == "files.slack.com":
			_, _ = rec.WriteString("body of " + filepath.Base(r.URL.Path))
		default:
			t.Errorf("unexpected request to %s", r.URL)
		}
		resp := rec.Result()
		resp.Request = r
		return resp
	})
	return &api.Client{API: slackapi.NewWithHTTP("xoxp-test", &http.Client{Transport: rt})}
}

func hosted(id, name string) map[string]any {
	return map[string]any{"id": id, "name": name, "url_private_download": "https://files.slack.com/" + id}
}

func ids(ids ...string) (out []downloadTarget) {
	for _, id := range ids {
		out = append(out, downloadTarget{fileID: id})
	}
	return out
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}

func TestDownloadAll_NameTaken(t *testing.T) {
	client := fakeSlack(t, map[string]map[string]any{"F1": hosted("F1", "image.png"), "F2": hosted("F2", "Image.png")})
	dir := t.TempDir()
	mine := filepath.Join(dir, "image.png")
	require.NoError(t, os.WriteFile(mine, []byte("mine"), 0o600))
	ctx, noop := context.Background(), func(downloadResult) {}

	res, err := downloadAll(ctx, client, ids("F1"), &downloadOptions{outDir: dir}, noop)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "image-F1.png"), res[0].Path)
	assert.Equal(t, "mine", readFile(t, mine))

	// Both names taken: this file was already downloaded.
	_, err = downloadAll(ctx, client, ids("F1"), &downloadOptions{outDir: dir}, noop)
	assert.ErrorContains(t, err, "already exists")

	// --force overwrites what was there, but not another file from this run.
	res, err = downloadAll(ctx, client, ids("F1", "F2"), &downloadOptions{outDir: dir, force: true}, noop)
	require.NoError(t, err)
	assert.Equal(t, "body of F1", readFile(t, res[0].Path))
	assert.Equal(t, "body of F2", readFile(t, res[1].Path))
	assert.Equal(t, mine, res[0].Path)
}

func TestDownloadAll_KeepsGoingAfterFailures(t *testing.T) {
	client := fakeSlack(t, map[string]map[string]any{
		"F1": hosted("F1", "a.txt"),
		"F2": {"id": "F2", "name": "Doc", "is_external": true, "url_private": "https://docs.google.com/d/1"},
		"F3": hosted("F3", "c.txt"),
	})
	dir := t.TempDir()
	res, err := downloadAll(context.Background(), client, ids("F1", "FMISSING", "F2", "F3", "F1"),
		&downloadOptions{outDir: dir}, func(downloadResult) {})
	require.Len(t, res, 2, "F1 is saved once")
	assert.Equal(t, "body of F3", readFile(t, res[1].Path))
	assert.ErrorIs(t, err, slackapi.ErrNotSlackHosted)
	assert.ErrorContains(t, err, "https://docs.google.com/d/1")
	assert.ErrorContains(t, err, "FMISSING")

	entries, _ := os.ReadDir(dir)
	assert.Len(t, entries, 2, "no temp files left behind")
}

// A failed download claims neither its name nor its ID.
func TestDownloadAll_FailureFreesNameAndID(t *testing.T) {
	broken := map[string]any{"id": "F1", "name": "image.png", "url_private_download": "https://files.slack.com/broken"}
	client := fakeSlack(t, map[string]map[string]any{"F1": hosted("F1", "image.png"), "F2": hosted("F2", "image.png")}, broken)
	dir := t.TempDir()
	targets := append([]downloadTarget{{channel: "C1", ts: "1.000001"}}, ids("F2", "F1")...)
	res, err := downloadAll(context.Background(), client, targets, &downloadOptions{outDir: dir}, func(downloadResult) {})
	assert.ErrorContains(t, err, "HTTP 500")
	require.Len(t, res, 2)
	assert.Equal(t, filepath.Join(dir, "image.png"), res[0].Path)
	assert.Equal(t, "body of F1", readFile(t, res[1].Path))
}

func TestDownloadAll_MessageWithBareFileID(t *testing.T) {
	client := fakeSlack(t, map[string]map[string]any{"F1": hosted("F1", "a.txt")}, map[string]any{"id": "FGONE"}, map[string]any{"id": "F1"})
	res, err := downloadAll(context.Background(), client, []downloadTarget{{channel: "C1", ts: "1.000001"}},
		&downloadOptions{outDir: t.TempDir()}, func(downloadResult) {})
	assert.ErrorContains(t, err, "FGONE")
	require.Len(t, res, 1, "one failed lookup doesn't stop the message's other files")
	assert.Equal(t, "body of F1", readFile(t, res[0].Path))
}
