package relaymode

import "testing"

func TestWebChatPaths(t *testing.T) {
	for _, tc := range []struct {
		path string
		chat bool
		mode int
	}{
		{"/api/chat", true, Unknown},
		{"/api/chat/", true, Unknown},
		{"/api/chat/models", true, Unknown},
		{"/api/chat/completions", true, ChatCompletions},
		{"/api/chat/completions/", true, Unknown},
		{"/api/chat/completions-extras", true, Unknown},
		{"/api/chat/embeddings", true, Unknown},
		{"/api/chat/models/embeddings", true, Unknown},
		{"/api/chatter", false, Unknown},
		{"/api/CHAT/completions", false, Unknown},
		{"/v1/chat/completions", false, ChatCompletions},
		{"/v1/embeddings", false, Embeddings},
	} {
		if got := IsWebChatPath(tc.path); got != tc.chat {
			t.Errorf("IsWebChatPath(%q) = %t, want %t", tc.path, got, tc.chat)
		}
		if got := GetByPath(tc.path); got != tc.mode {
			t.Errorf("GetByPath(%q) = %d, want %d", tc.path, got, tc.mode)
		}
	}
}
