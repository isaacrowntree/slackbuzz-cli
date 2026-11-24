package message

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/triptechtravel/slackbuzz-cli/internal/slackapi"
)

// A message's attachments are listed under its text with their IDs, so a
// reader of the plain output knows there are files and can fetch them with
// `file download <id>`; a message without files prints nothing extra.
func TestAttachmentLines(t *testing.T) {
	msg := &slackapi.Message{Files: []*slackapi.File{
		{ID: "F0CLJBGFWCD", Name: "image.png", Mimetype: "image/png", Size: 48213},
		{ID: "F0CL892A85V", Name: "", Title: "Pasted image", Mimetype: "image/png", Size: 2 << 20},
	}}
	assert.Equal(t, []string{
		"📎 image.png (image/png, 47 KB)  F0CLJBGFWCD",
		"📎 Pasted image (image/png, 2.0 MB)  F0CL892A85V",
	}, attachmentLines(msg))
	assert.Empty(t, attachmentLines(&slackapi.Message{}))
}
