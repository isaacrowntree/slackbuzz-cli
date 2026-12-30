package app

import (
	"slices"
	"testing"
)

// message send --as-bot @user (and agent mode) opens the DM with the bot token.
func TestBotCanOpenDMs(t *testing.T) {
	if !slices.Contains(botScopes, "im:write") {
		t.Error("bot scopes must include im:write")
	}
}
