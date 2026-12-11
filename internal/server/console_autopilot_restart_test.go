package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// Autopilot is the person's to switch off: a server restart (an update, a reboot) does not end it, stopping it does, and one
// that ran out while the server was down does not come back.
func TestAutopilotOutlivesARestart(t *testing.T) {
	m := newMCPHarness(t)
	const conv = "0123456789abcdef0123456789abcd01"
	state := func() (on bool, steps int) {
		var out struct {
			On    bool `json:"on"`
			Steps int  `json:"steps"`
		}
		json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/autopilot?conversation="+conv, nil), &out)
		return out.On, out.Steps
	}
	restart := func() { // the memory a restart loses, then what Start does
		autopilotMu.Lock()
		for k := range autopilots {
			if strings.HasSuffix(k, "|"+conv) {
				delete(autopilots, k)
			}
		}
		autopilotMu.Unlock()
		m.srv.restoreAutopilots(context.Background())
	}

	m.dev.expect(200, "POST", "/v1/assistant/autopilot/start", map[string]any{"conversation": conv, "steps": 5})
	restart()
	if on, steps := state(); !on || steps != 5 {
		t.Fatalf("after a restart autopilot reads on=%v steps=%d, want on with its 5-step limit", on, steps)
	}

	m.dev.expect(200, "POST", "/v1/assistant/autopilot/stop", map[string]any{"conversation": conv})
	restart()
	if on, _ := state(); on {
		t.Fatal("autopilot the person stopped came back after a restart")
	}

	// One whose time ran out while the server was down stays off, and is removed.
	key := autopilotKeyFor(Principal{UserID: "u", Name: "x"}, conv)
	m.srv.docs.Put(context.Background(), kindAutopilot, autopilotDocID(key), autopilotDoc{Key: key, Until: time.Now().Add(-time.Minute)})
	m.srv.restoreAutopilots(context.Background())
	autopilotMu.Lock()
	_, back := autopilots[key]
	autopilotMu.Unlock()
	var left autopilotDoc
	if back || m.srv.docs.Get(context.Background(), kindAutopilot, autopilotDocID(key), &left) == nil {
		t.Fatalf("an autopilot that ran out came back (in memory: %v) or was kept", back)
	}
}
