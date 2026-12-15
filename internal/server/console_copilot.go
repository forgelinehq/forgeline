package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// askCopilot asks GitHub's copilot program for one reply, with the server user's own copilot login. It is run like the
// claude backend: an empty scratch directory, a clean environment (but for proxy and CA settings), the prompt on stdin
// where the CLI reads it, and nothing it could act with: no tools, no MCP servers, no custom instructions, no updates. The program has no system-prompt option, so the instructions lead the prompt.
// model is the setting as typed; empty lets Copilot choose (its "auto").
func askCopilot(ctx context.Context, model, system string, turns []chatTurn) (string, modelUsage, error) {
	reply, use, err := askCopilotOnce(ctx, model, system, turns)
	var once *copilotTransient
	if err == nil || !errors.As(err, &once) || ctx.Err() != nil {
		return reply, use, err
	}
	// The program sometimes ends without a word in the middle of a long chat, and the same message works a moment later,
	// so a failure like that is tried once more before the person sees it.
	select {
	case <-ctx.Done():
		return "", use, err
	case <-time.After(copilotRetryWait):
	}
	reply, use2, err2 := askCopilotOnce(ctx, model, system, turns)
	use.Input, use.Output, use.Calls = use.Input+use2.Input, use.Output+use2.Output, use.Calls+use2.Calls
	use.Unknown = use.Unknown || use2.Unknown
	if err2 != nil {
		return "", use, fmt.Errorf("%w (tried twice)", err2)
	}
	return reply, use, nil
}

// copilotTransient is a failure worth one more try: the program ended badly, but not for a reason that would repeat
// (not installed, too long, out of quota, tools offered).
type copilotTransient struct{ msg string }

func (e *copilotTransient) Error() string { return e.msg }

var copilotRetryWait = 2 * time.Second

var copilotLasting = regexp.MustCompile(`(?i)quota|rate.?limit|unauthori[sz]ed|forbidden|not (logged|signed) in|authenticat|subscription|model .*not (available|supported)`)

func transientCopilot(msg string) error {
	if copilotLasting.MatchString(msg) {
		return errors.New(msg)
	}
	return &copilotTransient{msg}
}

func askCopilotOnce(ctx context.Context, model, system string, turns []chatTurn) (string, modelUsage, error) {
	dir, err := os.MkdirTemp("", "forgeline-copilot-")
	if err != nil {
		return "", modelUsage{}, err
	}
	defer os.RemoveAll(dir)
	var prompt strings.Builder
	prompt.WriteString("Follow these instructions for the whole conversation:\n<instructions>\n")
	prompt.WriteString(system)
	prompt.WriteString("\n</instructions>\n\n")
	for i, t := range turns {
		if i < len(turns)-1 {
			who := "Person"
			if t.Role == "assistant" {
				who = "Assistant"
			}
			fmt.Fprintf(&prompt, "%s: %s\n\n", who, t.Content)
		}
	}
	if len(turns) > 1 {
		prompt.WriteString("Now the person asks:\n")
	}
	prompt.WriteString(turns[len(turns)-1].Content)

	usageFile := filepath.Join(dir, "usage.json")
	help := copilotHelp(ctx)
	// --available-tools takes an allow list: naming a tool that does not exist leaves the model none. Given no value
	// at all, or --excluded-tools '*', the CLI (checked with 1.0.107) still offers bash, apply_patch, web_fetch and more.
	args := []string{"--output-format", "json", "--available-tools", noCopilotTool, "--disable-builtin-mcps", "--no-custom-instructions",
		"--no-auto-update", "--no-ask-user"}
	// Older CLIs (1.0.34) reject flags they do not know, so these are sent only when --help lists them.
	if strings.Contains(help, "--disable-client-telemetry") {
		args = append(args, "--disable-client-telemetry")
	}
	if strings.Contains(help, "--usage-output-file") {
		args = append(args, "--usage-output-file", usageFile)
	}
	if model != "" && !strings.HasPrefix(model, "claude-") && model != "sonnet" && model != "opus" && model != "haiku" {
		args = append(args, "--model", model)
	}
	// The prompt holds log text, which should not show in the process list, so it goes on stdin when the CLI reads a
	// piped prompt. An older CLI that does not waits for a person instead, so there it is passed with --prompt.
	// When --help could not be read (slow to start, or it failed), the CLI is most likely a current one: send on stdin.
	viaStdin := help == "" || strings.Contains(help, "piped stdin")
	if !viaStdin {
		if prompt.Len() > maxArgPrompt {
			// Linux takes at most 128 KB in one argument; past that the program does not even start.
			return "", modelUsage{}, fmt.Errorf("this conversation (%d KB) is too long for the installed copilot program, which takes the prompt as one argument (at most %d KB): update the copilot CLI on the server, or start a new chat", prompt.Len()>>10, maxArgPrompt>>10)
		}
		args = append(args, "--prompt", prompt.String())
	}
	cmd := exec.CommandContext(ctx, "copilot", args...)
	cmd.Dir = dir
	cmd.Env = copilotEnv()
	if viaStdin {
		cmd.Stdin = strings.NewReader(prompt.String())
	}
	var out, errb limitedBuffer
	out.max, errb.max = 4<<20, 1<<14
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		var nf *exec.Error
		if errors.As(err, &nf) {
			return "", modelUsage{}, errors.New("the copilot program is not installed on the server")
		}
		if ctx.Err() != nil {
			return "", modelUsage{}, errors.New(copilotTimeoutMessage(errb.b.String()))
		}
		return "", modelUsage{}, copilotRunError(err, errb.b.String(), out.b.Bytes(), prompt.Len())
	}
	if n := copilotToolCount(out.b.Bytes()); n > 0 {
		// A reply written by a model that could run commands is not trusted, whatever it says.
		return "", modelUsage{}, fmt.Errorf("copilot offered the model %d tools although Forgeline asked for none; refusing its reply (check the copilot CLI version)", n)
	}
	reply, failed := readCopilotOutput(out.b.Bytes())
	use := readCopilotUsage(usageFile)
	if failed != "" {
		return "", use, transientCopilot("copilot failed: " + truncate(failed, 240))
	}
	if reply == "" {
		return "", use, errors.New("the assistant sent an empty reply")
	}
	return reply, use, nil
}

const maxArgPrompt = 120 << 10

// copilotRunError says why the copilot program ended badly: what it wrote on stderr, else the error event in its output,
// else how it ended (an exit code or a signal), so the message is never empty. A long conversation is named as a likely
// cause, since a big prompt is what usually ends it without a word.
func copilotRunError(err error, stderr string, stdout []byte, promptLen int) error {
	why := firstLine(strings.TrimSpace(stderr))
	if why == "" {
		if _, failed := readCopilotOutput(stdout); failed != "" {
			why = failed
		}
	}
	how := err.Error() // "exit status 1", "signal: killed", or why it could not start
	if why == "" {
		why = how + ", with no output"
	} else if !strings.Contains(why, how) {
		why += " (" + how + ")"
	}
	msg := "copilot failed: " + truncate(why, 240)
	if promptLen > 200<<10 {
		msg += fmt.Sprintf(". This conversation is long (%d KB sent); start a new chat, or ask for a summary first", promptLen>>10)
	}
	return transientCopilot(msg)
}

// readCopilotOutput reads the JSON lines of `copilot --output-format json`: the last final message is the reply;
// an error event or a non-zero exit code in the result is a failure.
func readCopilotOutput(raw []byte) (reply, failed string) {
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		var ev struct {
			Type     string `json:"type"`
			ExitCode *int   `json:"exitCode"`
			Data     struct {
				Content string `json:"content"`
				Message string `json:"message"`
			} `json:"data"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch {
		case ev.Type == "assistant.message" && strings.TrimSpace(ev.Data.Content) != "":
			reply = strings.TrimSpace(ev.Data.Content)
		case strings.HasSuffix(ev.Type, ".error") || ev.Type == "error":
			failed = firstLine(ev.Data.Message)
			if failed == "" {
				failed = ev.Type // an error event with no message still says what kind of error it was
			}
		case ev.Type == "result" && ev.ExitCode != nil && *ev.ExitCode != 0 && failed == "":
			failed = fmt.Sprintf("exit code %d", *ev.ExitCode)
		}
	}
	return reply, failed
}

// readCopilotUsage reads the usage file: tokens in and out. Copilot counts premium requests, not dollars, so the
// cost stays unknown.
func readCopilotUsage(path string) modelUsage {
	use := modelUsage{Calls: 1}
	raw, err := os.ReadFile(path)
	var u struct {
		TokenDetails map[string]struct {
			TokenCount int64 `json:"tokenCount"`
		} `json:"tokenDetails"`
	}
	if err != nil || json.Unmarshal(raw, &u) != nil || len(u.TokenDetails) == 0 {
		use.Unknown = true
		return use
	}
	use.Input = u.TokenDetails["input"].TokenCount + u.TokenDetails["cache_read"].TokenCount + u.TokenDetails["cache_write"].TokenCount
	use.Output = u.TokenDetails["output"].TokenCount
	return use
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return s[strings.LastIndex(s, "\n")+1:]
}

// noCopilotTool is a tool name that does not exist, so the --available-tools allow list leaves the model none.
const noCopilotTool = "forgeline-no-tools"

// copilotEnvKeep is what a corporate network needs to reach GitHub: proxies and extra certificate authorities. Nothing
// else of the server's environment (its token, master key, cloud credentials, a GITHUB_TOKEN that would replace the
// login) is passed on.
var copilotEnvKeep = []string{"HTTPS_PROXY", "HTTP_PROXY", "ALL_PROXY", "NO_PROXY", "NODE_EXTRA_CA_CERTS", "NODE_USE_SYSTEM_CA", "SSL_CERT_FILE", "SSL_CERT_DIR"}

func copilotEnv() []string {
	env := []string{"HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8", "COPILOT_AUTO_UPDATE=false"}
	for _, k := range copilotEnvKeep {
		for _, name := range []string{k, strings.ToLower(k)} {
			if v, ok := os.LookupEnv(name); ok && v != "" {
				env = append(env, name+"="+v)
			}
		}
	}
	return env
}

var (
	copilotHelpMu   sync.Mutex
	copilotHelpText string
	copilotHelpAt   time.Time
	copilotHelpPath string
)

// copilotHelp is `copilot --help`, read at most every ten minutes (or when the program found on PATH changes), to tell
// which flags the installed CLI takes.
func copilotHelp(ctx context.Context) string {
	copilotHelpMu.Lock()
	defer copilotHelpMu.Unlock()
	path, _ := exec.LookPath("copilot")
	if copilotHelpText != "" && path == copilotHelpPath && time.Since(copilotHelpAt) < 10*time.Minute {
		return copilotHelpText
	}
	copilotHelpPath = path
	hctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(hctx, "copilot", "--help")
	cmd.Env = copilotEnv()
	out, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(out), "--prompt") {
		copilotHelpText = "" // not kept: the next message asks again instead of guessing for ten minutes
		return ""
	}
	copilotHelpText, copilotHelpAt = string(out), time.Now()
	return copilotHelpText
}

var copilotToolCountRE = regexp.MustCompile(`"tool_count":\s*(\d+)`)

// copilotToolCount is the most tools any model call in the output was offered, as the CLI reports it (0 when it does
// not say).
func copilotToolCount(raw []byte) int {
	most := 0
	for _, m := range copilotToolCountRE.FindAllSubmatch(raw, -1) {
		if n, err := strconv.Atoi(string(m[1])); err == nil && n > most {
			most = n
		}
	}
	return most
}

// copilotTimeoutMessage explains a copilot run that never answered. The usual cause on a company network is that the
// copilot program, started by the service with a small environment, cannot reach GitHub: it has no proxy or no company
// certificate authority, and it keeps retrying until the time is up. Saying so saves a long search.
func copilotTimeoutMessage(stderr string) string {
	msg := "the assistant took too long: the copilot program did not answer"
	if first := firstLine(strings.TrimSpace(stderr)); first != "" {
		msg += " (it said: " + truncate(first, 160) + ")"
	}
	return msg + ". On a company network this usually means it cannot reach GitHub because the service lacks the proxy or certificate settings of your shell: set " +
		strings.Join(copilotEnvKeep[:3], ", ") + " or NODE_EXTRA_CA_CERTS / SSL_CERT_FILE in the service's environment, then restart it. Check with: copilot -p \"say ok\" (works from your shell?)"
}

// copilotACPArgs are what the Copilot CLI is started with to be an agent over ACP: no built-in MCP servers (GitHub's own, which
// would use the server user's token), no custom instructions from the working directory, no updates. Flags older CLIs do not
// know are sent only when --help lists them.
func copilotACPArgs(help string, denyOwn bool) []string {
	args := []string{"--acp"}
	for _, f := range []string{"--disable-builtin-mcps", "--no-custom-instructions", "--no-auto-update", "--disable-client-telemetry"} {
		if help == "" || strings.Contains(help, f) {
			args = append(args, f)
		}
	}
	if denyOwn && (help == "" || strings.Contains(help, "--deny-tool")) {
		// Without the server's own tools the agent may use only Forgeline's. Answering its permission requests is not enough: the
		// CLI runs commands it judges read-only without asking. A deny rule wins over every allow, so its own shell, file, web and
		// memory tools are refused at launch; Forgeline's MCP tools are a different kind of rule and are not touched.
		for _, k := range []string{"shell", "write", "read", "url", "memory"} {
			args = append(args, "--deny-tool="+k)
		}
		if help == "" || strings.Contains(help, "--disallow-temp-dir") {
			args = append(args, "--disallow-temp-dir")
		}
	}
	return args
}
