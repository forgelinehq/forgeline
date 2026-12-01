package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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
	Enabled    bool      `json:"enabled"`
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

// hostUser is the operating-system user Forgeline runs as: whose files a host command can read.
func hostUser() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return "the server's user"
}

// hostEnvRE finds a command that reads a running process's environment, where Forgeline's own settings and tokens are.
var hostEnvRE = regexp.MustCompile(`/proc/[^\s;|&]*environ`)

// hostWrapper makes a fresh empty directory, runs the command in it with a short list of environment variables, and
// removes the directory. The server's own environment (its token, cloud credentials) is not passed on.
const hostWrapper = `d=$(mktemp -d /tmp/forgeline-host-XXXXXX) || exit 125; cd "$d" || exit 125; HOME="$d" bash -c "$1"; rc=$?; cd /; rm -rf "$d"; exit $rc`

func hostArgs(command string, seconds int) []string {
	return []string{"-i", "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C.UTF-8", "TERM=dumb",
		"timeout", "-k", "5", strconv.Itoa(seconds), "bash", "-c", hostWrapper, "_", command}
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
	case hostEnvRE.MatchString(a.Command):
		return refuse("a command that reads another process's environment is refused: it holds the server's own settings and tokens")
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
	rctx := context.WithValue(ctx, cmdLimitKey{}, time.Duration(a.Seconds+30)*time.Second)
	out, stderr, runErr := s.run(rctx, "env", hostArgs(a.Command, a.Seconds)...)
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
	text = strings.TrimSpace(shellOutput(text, nil))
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
	MayUse     bool     `json:"may_use"`
	User       string   `json:"user"`
	Developers []string `json:"developers,omitempty"` // administrators only
}

func (s *Server) handleGetHostShell(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	st := s.loadHostShell(r.Context())
	out := hostShellJSON{Enabled: st.Enabled, MayUse: hostShellFor(st, p), User: hostUser()}
	if p.Role.AtLeast(authn.Admin) {
		out.Developers = st.Developers
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePutHostShell(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Enabled    *bool    `json:"enabled"`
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
	st := HostShellSettings{Enabled: *q.Enabled, Developers: ids, UpdatedBy: p.Name, UpdatedAt: time.Now().UTC()}
	if err := s.docs.Put(ctx, kindSettings, idHostShell, st); err != nil {
		s.internalError(w, "saving the server shell setting", err)
		return
	}
	detail := "off"
	if st.Enabled {
		detail = "on, for administrators and: " + strings.Join(ids, ", ")
	}
	s.auditReq(r, "assistant.hostshell.update", "assistant", detail, true)
	writeJSON(w, http.StatusOK, hostShellJSON{Enabled: st.Enabled, MayUse: true, User: hostUser(), Developers: ids})
}

// hostShellOffered says whether the tool is shown: the shell is on, this person may use it, and a person is chatting
// who can be asked about each command.
func (s *Server) hostShellOffered(ctx context.Context) bool {
	return scopeFrom(ctx) == nil && permAskerFrom(ctx) != nil && hostShellFor(s.loadHostShell(ctx), principalFrom(ctx))
}
