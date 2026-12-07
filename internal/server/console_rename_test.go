package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRenamingAChatIsForItsOwnerAndKeepsSecretsOut(t *testing.T) {
	m := newMCPHarness(t)
	id := conversationOf(m.run(m.dev, map[string]any{"message": "which pipelines do we have?"}))
	path := "/v1/assistant/conversations/" + id

	var got ConversationSummaryJSON
	json.Unmarshal(m.dev.expect(200, "PATCH", path, map[string]any{"title": "  Pipeline   review "}), &got)
	if got.Title != "Pipeline review" {
		t.Fatalf("title = %q", got.Title)
	}
	if l := listConversations(t, m.dev); len(l) != 1 || l[0].Title != "Pipeline review" {
		t.Fatalf("list = %+v", l)
	}
	// A later question keeps the new name.
	m.run(m.dev, map[string]any{"message": "and the runs?", "conversationId": id})
	if l := listConversations(t, m.dev); l[0].Title != "Pipeline review" {
		t.Errorf("a new message replaced the title: %q", l[0].Title)
	}
	// Empty, shortened, and hidden secrets.
	m.dev.expect(400, "PATCH", path, map[string]any{"title": "   "})
	json.Unmarshal(m.dev.expect(200, "PATCH", path, map[string]any{"title": strings.Repeat("x", 300)}), &got)
	if len(got.Title) > conversationTitle+3 {
		t.Errorf("title not shortened: %d", len(got.Title))
	}
	key := "AKIA" + "ABCDEFGHIJKLMNOP"
	json.Unmarshal(m.dev.expect(200, "PATCH", path, map[string]any{"title": "key " + key}), &got)
	if strings.Contains(got.Title, key) {
		t.Errorf("a secret was kept in the title: %q", got.Title)
	}
	// Someone else cannot rename it, an administrator included, and a viewer cannot reach the route.
	m.admin.expect(404, "PATCH", path, map[string]any{"title": "mine now"})
	m.v.expect(403, "PATCH", path, map[string]any{"title": "x"})
	if l := listConversations(t, m.dev); strings.Contains(l[0].Title, "mine now") {
		t.Error("another person renamed the chat")
	}
	if !hasAudit(t, m.admin, "chat.rename") {
		t.Error("renaming is not audited")
	}
}
