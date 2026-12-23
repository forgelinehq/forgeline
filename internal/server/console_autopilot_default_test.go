package server

import (
	"encoding/json"
	"testing"
)

// A new chat starts on autopilot unless an administrator says otherwise, and never where autopilot is off.
func TestAutopilotIsOnByDefault(t *testing.T) {
	m := newMCPHarness(t)
	get := func() autopilotJSON {
		var out autopilotJSON
		json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/autopilot", nil), &out)
		return out
	}
	put := func(body map[string]any) { m.admin.expect(200, "PUT", "/v1/assistant/autopilot", body) }

	if g := get(); !g.Allowed || !g.OnByDefault {
		t.Fatalf("fresh server: %+v", g)
	}
	put(map[string]any{"on_by_default": false})
	if g := get(); !g.Allowed || g.OnByDefault {
		t.Fatalf("new chats on Ask: %+v", g)
	}
	put(map[string]any{"on_by_default": true})
	put(map[string]any{"allowed": false})
	if g := get(); g.Allowed || g.OnByDefault {
		t.Fatalf("autopilot off for everyone: %+v", g)
	}
	// Allowing it again keeps the other choice.
	put(map[string]any{"allowed": true})
	if g := get(); !g.OnByDefault {
		t.Fatalf("allowed again: %+v", g)
	}
	m.dev.expect(403, "PUT", "/v1/assistant/autopilot", map[string]any{"on_by_default": false})
}
