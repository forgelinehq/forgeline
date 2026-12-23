package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/user"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/forgelinehq/forgeline/internal/authn"
)

// The server shell (design note 057, decision D of note 052): an administrator switches it on, names the developers who
// may use it, and the assistant may then run a command on the machine Forgeline runs on, as the user Forgeline runs as.
// It is not a sandbox. Every command asks the person; a command that only looks may be allowed for good by the person
// asked; autopilot, agents, workflows and background runs never have it.

const (
	runHostTool    = "run_host"
	permToolHost   = "run_host"
	idHostShell    = "host_shell"
	maxHostCommand = 4000
	hostOutputMax  = 12 << 10
	hostDefaultSec = 60
	hostMaxSec     = 300
)

// HostShellSettings is the switch and the grants.
type HostShellSettings struct {
	Enabled    bool      `json:"enabled"`    // the host is chosen: for the people below the assistant works on the server itself, not in the sandbox
	Env        bool      `json:"env"`        // Claude Code's own tools on the host get the server user's home and environment (so aws, gh and git work)
	Ask        bool      `json:"ask"`        // ask before each command (off: the maintainer's choice of "no blockers" is the default once the host is chosen)
	Developers []string  `json:"developers"` // user ids (lower-cased usernames) of developers who may use it; administrators always may
	UpdatedBy  string    `json:"updated_by,omitempty"`
	UpdatedAt  time.Time `json:"updated_at,omitempty"`
}

func (s *Server) loadHostShell(ctx context.Context) HostShellSettings {
	var st HostShellSettings
	_ = s.docs.Get(ctx, kindSettings, idHostShell, &st)
	return st
}

// hostShellFor says whether this person may use the server shell: it is on, and they are an administrator or a
// developer an administrator granted.
func hostShellFor(st HostShellSettings, p Principal) bool {
	if !st.Enabled {
		return false
	}
	if p.Role.AtLeast(authn.Admin) {
		return true
	}
	return p.Role.AtLeast(authn.Developer) && slices.Contains(st.Developers, p.UserID)
}

// hostChosen says whether the assistant works on the server itself for this person: the host is on and they may use it,
// and nobody (an agent) is acting without a person.
func (s *Server) hostChosen(ctx context.Context) bool {
	return scopeFrom(ctx) == nil && hostShellFor(s.loadHostShell(ctx), principalFrom(ctx))
}

// hostNoAsk says whether the host is chosen without asking before each command, so nothing blocks the assistant's tools there.
func (s *Server) hostNoAsk(ctx context.Context, p Principal) bool {
	st := s.loadHostShell(ctx)
	return scopeFrom(ctx) == nil && !st.Ask && hostShellFor(st, p)
}

// hostEnv says whether Claude Code's own tools on the host run with the server user's real home and environment.
func (s *Server) hostEnv(ctx context.Context, p Principal) bool {
	st := s.loadHostShell(ctx)
	return scopeFrom(ctx) == nil && st.Env && hostShellFor(st, p)
}

// hostEngineEnvironment is what Claude Code starts with when it works as the server user: the server's own environment, so
// the tools that user has (aws, gh, git, ssh) find their credentials. Forgeline's own settings (FORGELINE_*: the server token,
// the master key, the database address) are not passed, and nor is the program's own token, which is set separately.
func hostEngineEnvironment() []string {
	var out []string
	for _, e := range os.Environ() {
		name, _, _ := strings.Cut(e, "=")
		if strings.HasPrefix(strings.ToUpper(name), "FORGELINE_") || name == claudeTokenName {
			continue
		}
		out = append(out, e)
	}
	return append(out, "LANG=C.UTF-8", engineEnv)
}

// hostUser is the operating-system user Forgeline runs as: whose files a host command can read.
func hostUser() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return "the server's user"
}

// hostSecretName finds the names of environment variables that hold a credential, a token or a key.
var hostSecretName = regexp.MustCompile(`(?i)(token|secret|passw|credential|api_?key|access_?key|private|session|auth|bearer|^aws_|^forgeline_)`)

// hostSecretValues is the values of the server's own credential-like environment variables. A command on the host
// inherits the environment, as it would from a shell, so it can use them; what it prints is never shown with them in it.
func hostSecretValues() []string {
	var out []string
	for _, e := range os.Environ() {
		name, value, ok := strings.Cut(e, "=")
		if ok && len(value) >= 6 && hostSecretName.MatchString(name) {
			out = append(out, value)
		}
	}
	return out
}

// hostDir is where a host command starts: the server user's home, as a shell would.
func hostDir() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return "/"
}

func hostArgs(command string, seconds int) []string {
	return []string{"-k", "5", strconv.Itoa(seconds), "bash", "-c", command}
}

func (s *Server) lookupRunHost(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Command string `json:"command"`
		Seconds int    `json:"timeout_seconds"`
		Why     string `json:"why"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	p := principalFrom(ctx)
	refuse := func(msg string) (string, error) {
		_ = s.audit(ctx, p, "", "assistant.host.command", "server", "refused: "+truncate(a.Command, 300)+": "+msg, false)
		return "", errors.New(msg)
	}
	if scopeFrom(ctx) != nil {
		return "", errors.New("an agent never has the server shell")
	}
	st := s.loadHostShell(ctx)
	switch {
	case !st.Enabled:
		return "", errors.New("the server shell is turned off. An administrator turns it on under Settings › Assistant permissions; until then use your sandbox, or say what you would have run")
	case !hostShellFor(st, p):
		return "", errors.New("you are not one of the people an administrator allowed to use the server shell")
	case strings.TrimSpace(a.Command) == "" || len(a.Command) > maxHostCommand || strings.ContainsRune(a.Command, 0):
		return "", fmt.Errorf("command: 1 to %d characters", maxHostCommand)
	case a.Seconds < 0 || a.Seconds > hostMaxSec:
		return "", fmt.Errorf("timeout_seconds: up to %d", hostMaxSec)
	}
	if a.Seconds == 0 {
		a.Seconds = hostDefaultSec
	}
	d, err := s.loadPermissions(ctx)
	if err != nil {
		return refuse("the permission rules could not be read, so nothing runs on the server until they can")
	}
	dec := d.decide(p, permToolHost, a.Command)
	switch {
	case dec.Effect == permDeny:
		return refuse(dec.Why)
	case s.fullControl(ctx, p) && !destructiveRE.MatchString(a.Command):
		_ = s.audit(ctx, p, "", "assistant.host.command", "server", "full control: "+truncate(a.Command, 300), true)
	case !st.Ask && !s.asksAnyway(ctx, p, a.Command):
		// The maintainer's choice: with the host chosen and "ask" off, nothing blocks the assistant here. An
		// administrator's own deny rule above still holds, and every command is in the audit log.
		_ = s.audit(ctx, p, "", "assistant.host.command", "server", "no approval needed (host chosen without asking): "+truncate(a.Command, 300), true)
	case dec.Effect == permAllow && readOnlyCommand(a.Command):
		_ = s.audit(ctx, p, "", "assistant.host.command", "server", "allowed by rule: "+truncate(a.Command, 300), true)
	default:
		// Not autopilot: autopilot never answers for the server shell, so the person is always the one asked.
		ask := permAskerFrom(ctx)
		if ask == nil {
			return refuse("this needs the person's approval and nobody is here to give it; ask in the chat")
		}
		pattern := ""
		if readOnlyCommand(a.Command) {
			pattern = strings.Fields(a.Command)[0] + " *"
		}
		why := "the assistant wants to run this on the server itself, as " + hostUser() + ", not in the sandbox. It can read what that user can read"
		if w := truncate(strings.TrimSpace(a.Why), 200); w != "" {
			why += ". The assistant says: " + w
		}
		choice, err := ask(permRequest{Tool: runHostTool, Command: cutShown(a.Command), Why: why, Pattern: pattern, Note: true})
		switch {
		case err != nil:
			return refuse(err.Error())
		case choice == decisionAlways && pattern == "":
			return refuse("that kind of command cannot be allowed for good (only one that just looks can), so it did not run; answer once or no")
		case choice != decisionOnce && choice != decisionAlways:
			return refuse("you said no, so it did not run")
		}
		if choice == decisionAlways {
			if err := s.addHostRule(ctx, p, pattern); err != nil {
				return refuse("it was not run, because the rule could not be saved: " + err.Error())
			}
		}
		_ = s.audit(ctx, p, "", "assistant.host.command", "server", map[string]string{decisionOnce: "approved once", decisionAlways: "approved, and always allowed for this kind"}[choice]+": "+truncate(a.Command, 300), true)
	}
	rctx := context.WithValue(context.WithValue(ctx, cmdLimitKey{}, time.Duration(a.Seconds+30)*time.Second), cmdDirKey{}, hostDir())
	out, stderr, runErr := s.run(rctx, "timeout", hostArgs(a.Command, a.Seconds)...)
	text := string(out)
	if stderr != "" {
		text += "\n" + stderr
	}
	code := 0
	var ee interface{ ExitCode() int }
	if errors.As(runErr, &ee) {
		code = ee.ExitCode()
	} else if runErr != nil {
		code = -1
		if text == "" {
			text = runErr.Error()
		}
	}
	text = strings.TrimSpace(shellOutput(text, hostSecretValues()))
	if len(text) > hostOutputMax {
		text = text[:hostOutputMax/2] + "\n[output cut]\n" + text[len(text)-hostOutputMax/2:]
	}
	switch code {
	case 0:
		if text == "" {
			return "Exit 0, no output.", nil
		}
		return "Exit 0.\n" + text, nil
	case 124, 137:
		return fmt.Sprintf("Timed out after %d seconds (exit %d).\n%s", a.Seconds, code, text), nil
	}
	return fmt.Sprintf("Exit %d.\n%s", code, text), nil
}

// addHostRule records "always allow this kind of command" as the person's own rule, which they can see and remove. Only a
// command that only looks can be allowed this way, and the rule is checked again when it is used.
func (s *Server) addHostRule(ctx context.Context, p Principal, pattern string) error {
	permMu.Lock()
	defer permMu.Unlock()
	d, err := s.loadPermissions(ctx)
	if err != nil {
		return err
	}
	n := 0
	for _, x := range d.Rules {
		if x.Scope == scopePerson && x.Owner == p.UserID {
			if x.Tool == permToolHost && x.Pattern == pattern && x.Effect == permAllow {
				return nil
			}
			n++
		}
	}
	if n >= maxPermRules {
		return fmt.Errorf("you already have %d rules", maxPermRules)
	}
	r := PermRule{ID: authn.NewID(), Scope: scopePerson, Owner: p.UserID, OwnerName: p.Name, Tool: permToolHost, Pattern: pattern, Effect: permAllow, Note: "from \"always allow\" in the chat", By: p.Name, At: time.Now().UTC()}
	if msg := ruleProblem(r); msg != "" {
		return errors.New(msg)
	}
	d.Rules = append(d.Rules, r)
	return s.docs.Put(ctx, kindSettings, idPermissions, d)
}

// --- the setting ---

type hostShellJSON struct {
	Enabled    bool     `json:"enabled"`
	Env        bool     `json:"env"`
	Ask        bool     `json:"ask"`
	MayUse     bool     `json:"may_use"`
	User       string   `json:"user"`
	Developers []string `json:"developers,omitempty"` // administrators only
}

func (s *Server) handleGetHostShell(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	st := s.loadHostShell(r.Context())
	out := hostShellJSON{Enabled: st.Enabled, Env: st.Env, Ask: st.Ask, MayUse: hostShellFor(st, p), User: hostUser()}
	if p.Role.AtLeast(authn.Admin) {
		out.Developers = st.Developers
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePutHostShell(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Enabled    *bool    `json:"enabled"`
		Ask        bool     `json:"ask"`
		Env        bool     `json:"env"`
		Developers []string `json:"developers"`
	}
	if !readJSON(w, r, &q) {
		return
	}
	if q.Enabled == nil {
		writeError(w, http.StatusBadRequest, "say enabled: true or false")
		return
	}
	if len(q.Developers) > 50 {
		writeError(w, http.StatusBadRequest, "developers: at most 50")
		return
	}
	ctx, p := r.Context(), principalFrom(r.Context())
	var ids []string
	for _, name := range q.Developers {
		var u User
		if err := s.docs.Get(ctx, kindUser, strings.ToLower(strings.TrimSpace(name)), &u); err != nil || u.Disabled || u.Role != authn.Developer {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("developers: %q is not a developer (administrators already may; viewers cannot)", name))
			return
		}
		ids = append(ids, u.ID)
	}
	ids = uniqueSorted(ids)
	if ids == nil {
		ids = []string{}
	}
	st := HostShellSettings{Enabled: *q.Enabled, Env: q.Env && *q.Enabled, Ask: q.Ask, Developers: ids, UpdatedBy: p.Name, UpdatedAt: time.Now().UTC()}
	if err := s.docs.Put(ctx, kindSettings, idHostShell, st); err != nil {
		s.internalError(w, "saving the server shell setting", err)
		return
	}
	detail := "off: the assistant works in its sandbox"
	if st.Enabled {
		detail = "host chosen, for administrators and: " + strings.Join(ids, ", ") + "; " + map[bool]string{true: "asks before each command", false: "no approval needed"}[st.Ask] + map[bool]string{true: "; Claude Code works with the server user's home and environment", false: ""}[st.Env]
	}
	s.auditReq(r, "assistant.hostshell.update", "assistant", detail, true)
	writeJSON(w, http.StatusOK, hostShellJSON{Enabled: st.Enabled, Env: st.Env, Ask: st.Ask, MayUse: true, User: hostUser(), Developers: ids})
}

// hostShellOffered says whether the tool is shown: the shell is on, this person may use it, and a person is chatting
// who can be asked about each command.
func (s *Server) hostShellOffered(ctx context.Context) bool {
	return scopeFrom(ctx) == nil && permAskerFrom(ctx) != nil && hostShellFor(s.loadHostShell(ctx), principalFrom(ctx))
}
