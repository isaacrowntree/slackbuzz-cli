//go:generate go run ../../cmd/gen-api -spec ../../api/specs/slack_web.json -out-dir .

// Hand-written types that aren't Slack methods or objects. Those come from
// the OpenAPI spec via cmd/gen-api; a method the spec lacks belongs in
// cmd/gen-api/patches.go, so its types, wrapper and scopes are generated too.
package slackapi

// HistoryPayload is the typed shape of a conversations.history /
// conversations.replies response body — used by callers that just want
// the messages without touching .Raw.
type HistoryPayload struct {
	Messages []*Message `json:"messages"`
	HasMore  bool       `json:"has_more,omitempty"`
}
