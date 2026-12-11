package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// A fake copilot program that records how it was started and answers in its JSON lines.
// modernCopilotHelp and oldCopilotHelp stand for what `copilot --help` lists in 1.0.107 and 1.0.34.
const modernCopilotHelp = "--fleet  combine with -i, -p, or piped stdin\n-p, --prompt <text>\n--disable-client-telemetry\n--usage-output-file <file>\n--available-tools [<tools>...]\n"
const oldCopilotHelp = "-p, --prompt <text>\n--available-tools [<tools>...]\n"

// fakeCopilot puts a copilot program on PATH that answers --help with help, records how it was started and what it
// read, and answers as Copilot does; toolCount is what it says the model was offered.
func fakeCopilot(t *testing.T, help string, toolCount int) (record string) {
	dir := t.TempDir()
	record = filepath.Join(dir, "record")
	os.WriteFile(filepath.Join(dir, "help"), []byte(help), 0o600)
	script := `#!/bin/sh
if [ "$1" = "--help" ]; then cat ` + filepath.Join(dir, "help") + `; exit 0; fi
{ echo "ARGS: $*" | tr '\n' ' '; echo; echo "SERVER=$FORGELINE_TOKEN"; echo "GH=$GITHUB_TOKEN"; echo "PROXY=$HTTPS_PROXY"; echo "CA=$NODE_EXTRA_CA_CERTS"; echo "PWD=$PWD"; echo "STDIN:"; cat; } > ` + record + `
usage=""
prev=""
for a in "$@"; do [ "$prev" = "--usage-output-file" ] && usage="$a"; prev="$a"; done
[ -n "$usage" ] && echo '{"tokenDetails":{"input":{"tokenCount":40},"cache_write":{"tokenCount":2},"output":{"tokenCount":7}}}' > "$usage"
echo '{"type":"session.usage_checkpoint","data":{"promptCacheBreakState":[{"models":{"m":{"tool_count":` + strconv.Itoa(toolCount) + `}}}]}}'
echo '{"type":"assistant.message","data":{"content":"Copilot says fine.","toolRequests":[]}}'
echo '{"type":"result","exitCode":0,"usage":{"premiumRequests":1}}'
`
	if err := os.WriteFile(filepath.Join(dir, "copilot"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return record
}

func TestAssistantCopilotBackend(t *testing.T) {
	t.Setenv("FORGELINE_TOKEN", "must-not-leak-0123456789")
	t.Setenv("GITHUB_TOKEN", "ghp-must-not-replace-the-login")
	t.Setenv("HTTPS_PROXY", "http://proxy.corp:8080")
	t.Setenv("NODE_EXTRA_CA_CERTS", "/etc/corp-ca.pem")
	h := newConsoleHarness(t)
	admin := h.adminBrowser("ada")
	admin.expect(200, "PUT", "/v1/integrations/assistant", map[string]any{"backend": "copilot"})

	for _, tc := range []struct {
		name      string
		help      string
		stdin     bool
		telemetry bool
	}{{"a CLI that reads a piped prompt", modernCopilotHelp, true, true}, {"an older CLI (1.0.34)", oldCopilotHelp, false, false}} {
		record := fakeCopilot(t, tc.help, 0)
		var reply ChatReply
		json.Unmarshal(admin.expect(200, "POST", "/v1/assistant/chat", map[string]any{"message": "Summarise the failed run."}), &reply)
		if reply.Reply != "Copilot says fine." {
			t.Fatalf("%s: reply = %q", tc.name, reply.Reply)
		}
		raw, _ := os.ReadFile(record)
		got := string(raw)
		args := got[:strings.Index(got, "\nSERVER=")]
		stdin := got[strings.Index(got, "STDIN:"):]
		for _, want := range []string{"--available-tools " + noCopilotTool, "--disable-builtin-mcps", "--no-custom-instructions", "--no-auto-update", "--no-ask-user", "--output-format json"} {
			if !strings.Contains(args, want) {
				t.Errorf("%s: copilot was started without %s: %s", tc.name, want, args)
			}
		}
		for _, bad := range []string{"--allow-all", "--yolo", "--model", "--excluded-tools"} {
			if strings.Contains(args, bad) {
				t.Errorf("%s: copilot args contain %q: %s", tc.name, bad, args)
			}
		}
		if tc.stdin != strings.Contains(stdin, "Summarise the failed run.") || tc.stdin == strings.Contains(args, "--prompt") || tc.stdin == strings.Contains(args, "Summarise") {
			t.Errorf("%s: the prompt should go %s:\nargs %s\n%s", tc.name, map[bool]string{true: "on stdin", false: "in --prompt"}[tc.stdin], args, stdin)
		}
		if tc.telemetry != strings.Contains(args, "--disable-client-telemetry") || tc.telemetry != strings.Contains(args, "--usage-output-file") {
			t.Errorf("%s: flags the CLI does not list must not be sent: %s", tc.name, args)
		}
		if strings.Contains(got, "must-not-leak") || strings.Contains(got, "ghp-must-not") {
			t.Errorf("%s: copilot saw the server's environment:\n%s", tc.name, got)
		}
		if !strings.Contains(got, "PROXY=http://proxy.corp:8080") || !strings.Contains(got, "CA=/etc/corp-ca.pem") {
			t.Errorf("%s: proxy and CA settings must reach copilot:\n%s", tc.name, got)
		}
		if !strings.Contains(got, "PWD="+os.TempDir()) || !strings.Contains(got, "forgeline-copilot-") {
			t.Errorf("%s: copilot did not run in a scratch directory:\n%s", tc.name, got)
		}
		if !strings.Contains(got, "<instructions>") {
			t.Errorf("%s: the instructions lead the prompt:\n%s", tc.name, got)
		}
	}

	// A model name is passed on; a Claude alias left in the settings is not.
	record := fakeCopilot(t, modernCopilotHelp, 0)
	admin.expect(200, "PUT", "/v1/integrations/assistant", map[string]any{"backend": "copilot", "model": "gpt-6-luna"})
	admin.expect(200, "POST", "/v1/assistant/chat", map[string]any{"message": "hi"})
	if raw, _ := os.ReadFile(record); !strings.Contains(string(raw), "--model gpt-6-luna") {
		t.Errorf("the model was not passed: %s", raw)
	}
	admin.expect(200, "PUT", "/v1/integrations/assistant", map[string]any{"backend": "copilot", "model": "sonnet"})
	admin.expect(200, "POST", "/v1/assistant/chat", map[string]any{"message": "hi"})
	if raw, _ := os.ReadFile(record); strings.Contains(string(raw), "--model") {
		t.Errorf("a Claude alias was passed to copilot: %s", raw)
	}

	// A CLI that offered the model tools anyway: its reply is refused.
	fakeCopilot(t, modernCopilotHelp, 25)
	resp, body := admin.do("POST", "/v1/assistant/chat", map[string]any{"message": "hi"})
	if resp.StatusCode == 200 || !strings.Contains(string(body), "offered the model 25 tools") {
		t.Errorf("a reply from a model with tools was accepted: %d %s", resp.StatusCode, body)
	}
}

func TestReadCopilotOutput(t *testing.T) {
	cases := []struct{ raw, reply, failed string }{
		{`{"type":"assistant.message","data":{"content":"first"}}` + "\n" + `{"type":"assistant.message","data":{"content":"  last  "}}` + "\n" + `{"type":"result","exitCode":0}`, "last", ""},
		{`{"type":"session.error","data":{"message":"quota exceeded\nmore"}}` + "\n" + `{"type":"result","exitCode":1}`, "", "quota exceeded more"},
		{`{"type":"result","exitCode":2}`, "", "exit code 2"},
		{"not json\n" + `{"type":"assistant.message","data":{"content":"ok"}}`, "ok", ""},
	}
	for _, c := range cases {
		if r, f := readCopilotOutput([]byte(c.raw)); r != c.reply || f != c.failed {
			t.Errorf("%q: got %q %q", c.raw, r, f)
		}
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "u.json")
	os.WriteFile(p, []byte(`{"tokenDetails":{"input":{"tokenCount":3},"cache_read":{"tokenCount":10},"cache_write":{"tokenCount":5},"output":{"tokenCount":4}}}`), 0o600)
	if u := readCopilotUsage(p); u.Input != 18 || u.Output != 4 || u.Unknown || u.Calls != 1 {
		t.Errorf("usage = %+v", u)
	}
	if u := readCopilotUsage(filepath.Join(dir, "missing")); !u.Unknown {
		t.Errorf("missing usage must be unknown: %+v", u)
	}
}

// TestCopilotReal makes one real call (one premium request) with the installed, logged-in copilot program.
func TestCopilotReal(t *testing.T) {
	if os.Getenv("FORGELINE_COPILOT_REAL") == "" {
		t.Skip("set FORGELINE_COPILOT_REAL=1 to make one real copilot call")
	}
	// askCopilot refuses a reply if the CLI reports any tool offered to the model, so a pass here also checks that
	// --available-tools with a name that does not exist leaves none.
	reply, use, err := askCopilot(context.Background(), "", "Answer in one word.", []chatTurn{{Role: "user", Content: "What colour is a clear daytime sky?"}})
	if err != nil || !strings.Contains(strings.ToLower(reply), "blue") {
		t.Fatalf("reply %q, err %v", reply, err)
	}
	t.Logf("reply %q, tokens in %d out %d", reply, use.Input, use.Output)
}

// A copilot that never answers (on a company network, because it cannot reach GitHub) ends with a message that names the
// likely cause and the settings that fix it, not only "took too long".
func TestCopilotTimeoutExplainsItself(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then echo '--prompt'; exit 0; fi\necho 'unable to get issuer certificate' >&2\nsleep 30\n"
	if err := os.WriteFile(filepath.Join(dir, "copilot"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	_, _, err := askCopilot(ctx, "", "sys", []chatTurn{{Role: "user", Content: "hi"}})
	if err == nil {
		t.Fatal("a copilot that never answers gave no error")
	}
	for _, want := range []string{"took too long", "unable to get issuer certificate", "NODE_EXTRA_CA_CERTS", "HTTPS_PROXY"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// A copilot that ends with no output at all still says how it ended, never an empty "copilot failed:".
func TestCopilotFailureAlwaysSaysWhy(t *testing.T) {
	old := copilotRetryWait
	copilotRetryWait = 10 * time.Millisecond
	t.Cleanup(func() { copilotRetryWait = old })
	cases := []struct{ name, body, want string }{
		{"silent exit", "exit 3", "exit status 3, with no output"},
		{"killed", "kill -9 $$", "signal: killed"},
		{"error event without a message", `echo '{"type":"session.error","data":{}}'; exit 1`, "session.error (exit status 1)"},
		{"stderr", "echo 'rate limited' >&2; exit 1", "rate limited (exit status 1)"},
	}
	for _, c := range cases {
		dir := t.TempDir()
		script := "#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then echo '--prompt piped stdin'; exit 0; fi\ncat >/dev/null\n" + c.body + "\n"
		if err := os.WriteFile(filepath.Join(dir, "copilot"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
		resetCopilotHelp()
		_, _, err := askCopilot(context.Background(), "", "sys", []chatTurn{{Role: "user", Content: "hi"}})
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want it to contain %q", c.name, err, c.want)
		}
	}
}

// An old CLI takes the prompt as one argument; past Linux's limit for one argument it would not even start, so the
// conversation's length is named instead.
func TestCopilotLongPromptOnAnOldCLI(t *testing.T) {
	record := fakeCopilot(t, "--prompt", 0)
	resetCopilotHelp()
	long := strings.Repeat("a long line of earlier conversation\n", 5000)
	_, _, err := askCopilot(context.Background(), "", "sys", []chatTurn{{Role: "user", Content: long}})
	if err == nil || !strings.Contains(err.Error(), "too long for the installed copilot program") {
		t.Fatalf("error %v", err)
	}
	if b, _ := os.ReadFile(record); strings.Contains(string(b), "--output-format") {
		t.Error("the program was started with a prompt it cannot take")
	}
}

// When --help cannot be read the prompt goes on stdin, and the failure is not remembered.
func TestCopilotHelpFailureUsesStdin(t *testing.T) {
	dir := t.TempDir()
	rec := filepath.Join(dir, "args")
	script := "#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then exit 1; fi\necho \"$@\" > " + rec + "\ncat >/dev/null\necho '{\"type\":\"assistant.message\",\"data\":{\"content\":\"ok\"}}'\n"
	if err := os.WriteFile(filepath.Join(dir, "copilot"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	resetCopilotHelp()
	reply, _, err := askCopilot(context.Background(), "", "sys", []chatTurn{{Role: "user", Content: "hi"}})
	if err != nil || reply != "ok" {
		t.Fatalf("reply %q err %v", reply, err)
	}
	if b, _ := os.ReadFile(rec); strings.Contains(string(b), "--prompt") {
		t.Errorf("the prompt went as an argument: %s", b)
	}
	if copilotHelpText != "" {
		t.Error("a failed --help is not kept")
	}
}

func resetCopilotHelp() {
	copilotHelpMu.Lock()
	copilotHelpText, copilotHelpPath = "", ""
	copilotHelpMu.Unlock()
}

// A failure in the middle of a chat is tried once more; one that would repeat (out of quota) is not.
func TestCopilotRetriesAOneOffFailure(t *testing.T) {
	old := copilotRetryWait
	copilotRetryWait = 10 * time.Millisecond
	t.Cleanup(func() { copilotRetryWait = old })
	run := func(first string) (string, error, int) {
		dir := t.TempDir()
		count := filepath.Join(dir, "count")
		script := "#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then echo '--prompt piped stdin'; exit 0; fi\ncat >/dev/null\necho x >> " + count + "\n" +
			"if [ $(wc -l < " + count + ") -eq 1 ]; then " + first + "; fi\necho '{\"type\":\"assistant.message\",\"data\":{\"content\":\"second time\"}}'\n"
		os.WriteFile(filepath.Join(dir, "copilot"), []byte(script), 0o755)
		t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
		resetCopilotHelp()
		reply, _, err := askCopilot(context.Background(), "", "sys", []chatTurn{{Role: "user", Content: "hi"}})
		b, _ := os.ReadFile(count)
		return reply, err, strings.Count(string(b), "x")
	}
	if reply, err, n := run("exit 1"); err != nil || reply != "second time" || n != 2 {
		t.Errorf("a silent failure: reply %q err %v, %d runs", reply, err, n)
	}
	if _, err, n := run("echo 'monthly quota exceeded' >&2; exit 1"); err == nil || n != 1 {
		t.Errorf("out of quota is not tried again: err %v, %d runs", err, n)
	}
}
