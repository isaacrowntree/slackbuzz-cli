package file

import (
	"testing"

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
	assert.Equal(t, "F1", safeName("", "F1"))
	assert.Equal(t, "F1", safeName("..", "F1"))
}
