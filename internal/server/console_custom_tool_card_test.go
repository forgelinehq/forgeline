package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func saveToolReply(spec map[string]any, id string) string {
	args := map[string]any{"action": "save_tool", "spec": spec}
	if id != "" {
		args["tool"] = id
	}
	return lookupReply("prepare_action", args)
}

// shownCard is a card as the chat is sent it.
type shownCard struct {
	ID      string   `json:"id"`
	Effects []string `json:"effects"`
	Detail  string   `json:"detail"`
	Done    bool     `json:"done"`
}

func toolCards(t *testing.T, frames []map[string]any) []shownCard {
	t.Helper()
	var out []shownCard
	for _, f := range actionsIn(frames) {
		var c shownCard
		b, _ := json.Marshal(f)
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func TestTheAssistantWritesAToolOnACardAndCannotApproveIt(t *testing.T) {
	m, f := toolsHarness(t)
	m.admin.expect(200, "PUT", "/v1/ai/custom-tools/settings", map[string]any{"enabled": false})
	if cards := toolCards(t, m.run(m.dev, map[string]any{"message": "make it"}, saveToolReply(toolBody("Echo", "hi"), ""), "ok")); len(cards) != 0 || !strings.Contains(m.llm.lastUser(1), "tools are off") {
		t.Errorf("tools off: %v %s", cards, m.llm.lastUser(1))
	}
	m.admin.expect(200, "PUT", "/v1/ai/custom-tools/settings", map[string]any{"enabled": true})

	// What is not a valid tool gets no card, and says why.
	bad := toolBody("Echo", "hi")
	bad["approval"] = map[string]any{"version": 1}
	for name, spec := range map[string]map[string]any{
		"an extra field": bad,
		"no tests":       {"name": "Echo", "description": "d", "definition": map[string]any{"base": "python:3.14-slim", "run": []string{"python"}}},
	} {
		if cards := toolCards(t, m.run(m.dev, map[string]any{"message": "make it"}, saveToolReply(spec, ""), "ok")); len(cards) != 0 {
			t.Errorf("%s got a card", name)
		}
	}
	if cards := toolCards(t, m.run(m.dev, map[string]any{"message": "make it"}, saveToolReply(toolBody("Echo", "hi"), "nope"), "ok")); len(cards) != 0 || !strings.Contains(m.llm.lastUser(1), "to make a new one") {
		t.Errorf("a new version of a missing tool: %v %s", cards, m.llm.lastUser(1))
	}

	spec := toolBody("Echo", "hi")
	def := spec["definition"].(map[string]any)
	long := def["files"].([]map[string]any)
	long[0]["content"] = long[0]["content"].(string) + strings.Repeat("# padding\n", 2000) + "# the last line"
	def["hosts"], def["secrets"] = []string{"api.example.com"}, []string{"TICKETS_TOKEN"}
	cards := toolCards(t, m.run(m.dev, map[string]any{"message": "make it"}, saveToolReply(spec, ""), "ok"))
	if len(cards) != 1 {
		t.Fatalf("cards = %v: %s", cards, m.llm.lastUser(1))
	}
	card := cards[0]
	shown := card.Detail + strings.Join(card.Effects, "\n")
	for _, f := range def["files"].([]map[string]any) {
		if !strings.Contains(shown, f["content"].(string)) {
			t.Errorf("the card does not show %s", f["path"])
		}
	}
	for _, want := range []string{"api.example.com", "TICKETS_TOKEN", "approves", "python:3.14-slim", "Test "} {
		if !strings.Contains(shown, want) {
			t.Errorf("the card does not say %q:\n%s", want, shown)
		}
	}
	if told := m.llm.lastUser(1); !strings.Contains(told, "nothing else to press") {
		t.Errorf("the assistant is not told Confirm builds it: %s", told)
	}
	// Nothing happens before Confirm.
	m.dev.expect(404, "GET", "/v1/ai/custom-tools/echo", nil)
	if len(f.specs) != 0 {
		t.Fatal("built before Confirm")
	}
	out := string(m.dev.expect(200, "POST", "/v1/assistant/actions/"+card.ID+"/confirm", map[string]any{}))
	if !strings.Contains(out, "started its build") || !strings.Contains(out, "/tools/echo?version=1") || !strings.Contains(out, "called tool_echo") {
		t.Errorf("confirm = %s", out)
	}
	m.checked("echo", 1)
	view := string(m.dev.expect(200, "GET", "/v1/assistant/actions/"+card.ID+"/run", nil))
	if !strings.Contains(view, `"succeeded"`) || !strings.Contains(view, "build and tests") {
		t.Errorf("view = %s", view)
	}
	saved := decodeTool(m.dev.expect(200, "GET", "/v1/ai/custom-tools/echo", nil))
	if saved.Approval != nil || saved.Versions[0].ByRole != "developer" {
		t.Errorf("saved = %+v", saved)
	}
	if aud := string(m.admin.expect(200, "GET", "/v1/audit?action=ai.tool.create", nil)); !strings.Contains(aud, "written by the assistant") {
		t.Error("the audit log does not say the assistant wrote it")
	}

	// A corrected version of the same tool; a failing test shows on the card.
	f.mu.Lock()
	f.out = func(string) (string, error) { return "wrong", nil }
	f.mu.Unlock()
	next := toolBody("Echo", "hello")
	delete(next, "name")
	cards = toolCards(t, m.run(m.dev, map[string]any{"message": "fix it"}, saveToolReply(next, "echo"), "ok"))
	if len(cards) != 1 || !strings.Contains(cards[0].Effects[0], "version 2") {
		t.Fatalf("cards = %+v", cards)
	}
	m.dev.expect(200, "POST", "/v1/assistant/actions/"+cards[0].ID+"/confirm", map[string]any{})
	m.checked("echo", 2)
	if view := string(m.dev.expect(200, "GET", "/v1/assistant/actions/"+cards[0].ID+"/run", nil)); !strings.Contains(view, `"failed"`) {
		t.Errorf("view = %s", view)
	}

	// Another base image: a developer's is saved and waits for an administrator to build it.
	other := toolBody("Other", "hi")
	other["definition"].(map[string]any)["base"] = "alpine:3"
	cards = toolCards(t, m.run(m.dev, map[string]any{"message": "make it"}, saveToolReply(other, ""), "ok"))
	if len(cards) != 1 || !strings.Contains(strings.Join(cards[0].Effects, " "), "administrator has to build it") {
		t.Fatalf("cards = %+v", cards)
	}
	if out := string(m.dev.expect(200, "POST", "/v1/assistant/actions/"+cards[0].ID+"/confirm", map[string]any{})); !strings.Contains(out, "was not built") {
		t.Errorf("confirm = %s", out)
	}
	if view := string(m.dev.expect(200, "GET", "/v1/assistant/actions/"+cards[0].ID+"/run", nil)); !strings.Contains(view, "not been built") {
		t.Errorf("view = %s", view)
	}

	// A card prepared while tools were on does nothing once they are off.
	cards = toolCards(t, m.run(m.dev, map[string]any{"message": "make it"}, saveToolReply(toolBody("Late", "hi"), ""), "ok"))
	m.admin.expect(200, "PUT", "/v1/ai/custom-tools/settings", map[string]any{"enabled": false})
	m.dev.expect(409, "POST", "/v1/assistant/actions/"+cards[0].ID+"/confirm", map[string]any{})
	m.dev.expect(404, "GET", "/v1/ai/custom-tools/late", nil)
}

func TestAutopilotBuildsAWrittenToolOnlyWhenNothingIsDownloaded(t *testing.T) {
	m, f := toolsHarness(t)
	on := map[string]any{"autopilot": map[string]any{"minutes": 5, "steps": 20}}
	with := func(name string, change func(def map[string]any)) shownCard {
		spec := toolBody(name, "hi")
		change(spec["definition"].(map[string]any))
		msg := map[string]any{"message": "make it"}
		for k, v := range on {
			msg[k] = v
		}
		cards := toolCards(t, m.run(m.admin, msg, saveToolReply(spec, ""), "ok"))
		if len(cards) != 1 {
			t.Fatalf("%s: cards = %+v: %s", name, cards, m.llm.lastUser(1))
		}
		return cards[0]
	}
	if c := with("Install", func(d map[string]any) { d["install"] = "pip install --target . six==1.17.0" }); c.Done {
		t.Errorf("an install ran under autopilot: %+v", c)
	}
	if c := with("Image", func(d map[string]any) { d["base"] = "alpine:3" }); c.Done {
		t.Errorf("another image was built under autopilot: %+v", c)
	}
	if len(f.specs) != 0 {
		t.Error("something ran")
	}
	if c := with("Plain", func(map[string]any) {}); !c.Done {
		t.Errorf("a build that downloads nothing waited: %+v", c)
	}
	m.checked("plain", 1)
}
