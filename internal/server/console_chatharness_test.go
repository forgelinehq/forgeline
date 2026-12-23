package server

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/forgelinehq/forgeline/internal/authn"
	"github.com/forgelinehq/forgeline/internal/executor"
)

type harnessList struct {
	Default   string
	Harnesses []chatHarness
}

func listHarnesses(t *testing.T, b *browser) harnessList {
	t.Helper()
	var out harnessList
	if err := json.Unmarshal(b.expect(200, "GET", "/v1/assistant/harnesses", nil), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func harnessIDs(l harnessList) []string {
	var out []string
	for _, h := range l.Harnesses {
		out = append(out, h.ID)
	}
	return out
}

// A person picks the model of a chat; only what is set up is offered and accepted, and the setting is left alone.
func TestChatPicksItsModel(t *testing.T) {
	was := onPath
	onPath = func(string) bool { return false }
	t.Cleanup(func() { onPath = was })
	llm := newFakeAnthropic(t)
	h := newHarness(t, &executor.Fake{})
	admin := h.adminBrowser("ada")
	admin.createUser("dev", authn.Developer)
	admin.createUser("view", authn.Viewer)
	dev := h.login("dev")

	if l := listHarnesses(t, dev); len(l.Harnesses) != 0 {
		t.Fatalf("with the assistant off: %v", harnessIDs(l))
	}
	admin.expect(200, "PUT", "/v1/integrations/assistant", map[string]any{"backend": "api", "api_key": assistKey, "api_base": llm.srv.URL})

	l := listHarnesses(t, dev)
	if l.Default != harnessForgeline || !slices.Equal(harnessIDs(l), []string{harnessForgeline}) {
		t.Fatalf("offered = %v (default %s)", harnessIDs(l), l.Default)
	}
	ask := func(want int, extra map[string]any) {
		body := map[string]any{"message": "hi"}
		for k, v := range extra {
			body[k] = v
		}
		dev.expect(want, "POST", "/v1/assistant/chat", body)
	}
	ask(200, map[string]any{"model": "claude-opus-5-6"})
	if got := llm.last()["model"]; got != "claude-opus-5-6" {
		t.Errorf("asked model %v", got)
	}
	ask(200, nil)
	if got := llm.last()["model"]; got != defaultAssistModel {
		t.Errorf("without a choice, asked model %v", got)
	}
	ask(400, map[string]any{"model": "claude-not-a-model"})
	ask(400, map[string]any{"harness": "codex"})
	ask(400, map[string]any{"harness": harnessClaude})
	h.login("view").expect(403, "GET", "/v1/assistant/harnesses", nil)
}

// What is offered follows what is set up, and a program on the server itself is for administrators.
func TestChatHarnessesOffered(t *testing.T) {
	was := onPath
	onPath = func(name string) bool { return name == "claude" || name == "copilot" }
	t.Cleanup(func() { onPath = was })
	llm := newFakeAnthropic(t)
	h := newHarness(t, &executor.Fake{})
	admin := h.adminBrowser("ada")
	admin.createUser("dev", authn.Developer)
	dev := h.login("dev")
	admin.expect(200, "PUT", "/v1/integrations/assistant", map[string]any{"backend": "api", "api_key": assistKey, "api_base": llm.srv.URL})

	if got := harnessIDs(listHarnesses(t, admin)); !slices.Equal(got, []string{harnessForgeline, harnessClaude, "copilot"}) {
		t.Errorf("administrator is offered %v", got)
	}
	if got := harnessIDs(listHarnesses(t, dev)); !slices.Equal(got, []string{harnessForgeline}) {
		t.Errorf("developer is offered %v", got)
	}
	dev.expect(400, "POST", "/v1/assistant/chat", map[string]any{"message": "hi", "harness": harnessClaude})
}

// Settings a choice stands for.
func TestChooseHarnessSettings(t *testing.T) {
	was := onPath
	onPath = func(string) bool { return true }
	t.Cleanup(func() { onPath = was })
	h := newHarness(t, &executor.Fake{})
	admin := h.adminBrowser("ada")
	admin.expect(200, "PUT", "/v1/integrations/assistant", map[string]any{"backend": "cli"})
	s := h.srv
	ctx := context.WithValue(context.Background(), principalKey{}, Principal{Name: "ada", Role: authn.Admin, UserID: "ada"})

	got, err := s.chooseHarness(ctx, harnessClaude, "claude-opus-5-6")
	if st := s.loadAssistant(got); err != nil || st.Backend != assistEngine || st.Model != "claude-opus-5-6" {
		t.Fatalf("claude: %+v %v", st, err)
	}
	got, err = s.chooseHarness(ctx, "copilot", "gpt-5.6")
	if st := s.loadAssistant(got); err != nil || st.Backend != assistCopilot || st.agentModel != "gpt-5.6" {
		t.Fatalf("copilot: %+v %v", st, err)
	}
	if _, err := s.chooseHarness(ctx, "copilot", "x; rm -rf /"); err == nil {
		t.Fatal("a model name a shell would read was accepted")
	}
	// An agent run from the chat keeps the configured setting.
	agent := context.WithValue(got, agentScopeKey{}, &agentScope{})
	if st := s.loadAssistant(agent); st.Backend != assistCLI {
		t.Fatalf("an agent's setting = %+v", st)
	}
}

// A program that keeps its own session forgets it when another harness answered in between.
func TestSwitchingHarnessDropsTheOldSession(t *testing.T) {
	h := newHarness(t, &executor.Fake{})
	s, ctx, conv := h.srv, context.Background(), randomID()
	s.noteHarness(ctx, conv, harnessClaude)
	s.saveEngineSession(ctx, conv, "abc", "host")
	s.noteHarness(ctx, conv, harnessClaude)
	if got := s.engineSession(ctx, conv, "host"); got != "abc" {
		t.Fatalf("same harness lost its session: %q", got)
	}
	s.noteHarness(ctx, conv, harnessForgeline)
	if got := s.engineSession(ctx, conv, "host"); got != "" {
		t.Fatalf("after a switch the session is still %q", got)
	}
}

const consoleHarnessCheck = `import { choiceOf, keepChoice, usable, choiceFields } from './harness.mjs';
let failed = 0;
const eq = (n, got, want) => { if (JSON.stringify(got) !== JSON.stringify(want)) { failed++; console.error(n + ' ' + JSON.stringify(got)); } };
const offered = { default: 'forgeline', harnesses: [
  { id: 'forgeline', models: [{ id: '' }, { id: 'm1' }] },
  { id: 'claude', models: [{ id: '' }, { id: 'm2' }] },
  { id: 'copilot', custom_model: true, models: [{ id: '' }] },
] };
eq('nothing picked sends nothing', choiceFields(usable({}, offered), offered), {});
eq('a model', choiceFields(usable({ harness: 'forgeline', model: 'm1' }, offered), offered), { harness: 'forgeline', model: 'm1' });
eq('another harness', choiceFields(usable({ harness: 'claude' }, offered), offered), { harness: 'claude' });
eq('a model that is gone', usable({ harness: 'claude', model: 'old' }, offered), { harness: 'claude', model: '' });
eq('a harness that is gone does not keep its model', usable({ harness: 'codex', model: 'm1' }, offered), { harness: 'forgeline', model: '' });
eq('a typed model stays', usable({ harness: 'copilot', model: 'gpt-x' }, offered), { harness: 'copilot', model: 'gpt-x' });
eq('nothing offered', usable({ harness: 'claude' }, { default: 'forgeline', harnesses: [] }), { harness: '', model: '' });
let raw = keepChoice('', 'ada', 'c1', { harness: 'claude', model: 'm2' });
eq('a chat comes back', choiceOf(raw, 'ada', 'c1'), { harness: 'claude', model: 'm2' });
eq('a new chat takes the last', choiceOf(raw, 'ada', ''), { harness: 'claude', model: 'm2' });
eq('an older chat without one takes the default', choiceOf(raw, 'ada', 'c2'), {});
eq('another person does not get it', choiceOf(raw, 'sam', 'c1'), {});
eq('broken storage', choiceOf('{', 'ada', 'c1'), {});
let many = '';
for (let i = 0; i < 105; i++) many = keepChoice(many, 'ada', 'k' + i, { harness: 'claude' });
eq('the oldest are forgotten', Object.keys(JSON.parse(many).chats).length, 100);
if (failed) process.exit(1);
`

func TestConsoleHarnessChoice(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	src, err := uiFiles.ReadFile("ui/lib/harness.js")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, body := range map[string][]byte{"harness.mjs": src, "check.mjs": []byte(consoleHarnessCheck)} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command(node, filepath.Join(dir, "check.mjs")).CombinedOutput(); err != nil {
		t.Errorf("%s", out)
	}
	page, _ := uiFiles.ReadFile("ui/lib/assistant.js")
	if !strings.Contains(string(page), "choiceFields(choice, offered)") {
		t.Error("the panel does not send the choice")
	}
}
