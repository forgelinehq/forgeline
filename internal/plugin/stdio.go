package plugin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/forgelinehq/forgeline/internal/mcp"
)

// Stdio MCP servers (design note 060): a command line such as `npx -y @scope/pkg@1.2.3` or `uvx pkg==1.2.3`, run as
// written, in a container by default or on this machine when an administrator opts in. The process is kept between
// calls and stopped after it has been idle for a while. Nothing here runs through a shell.

// Runtime images for the container runner, pinned by digest (checked 2026-12-02: Node 24, uv 0.9 with Python 3.14).
const (
	NodeImage = "node@sha256:f3690d9da7fcdea20facb2f14f08cbd0f6e442164d8b4bae44f11e850597b48f"
	UVImage   = "ghcr.io/astral-sh/uv@sha256:7cf77f594be8042dab6daa9fe326f90962252268b4f120a7f5dccce4d947e6c1"
)

// Runners for a stdio server.
const (
	RunContainer = "container"
	RunHost      = "host"
)

var (
	npmHosts = []string{"registry.npmjs.org"}
	pyHosts  = []string{"pypi.org", "files.pythonhosted.org"}

	npmPinRE = regexp.MustCompile(`^(@[a-z0-9][a-z0-9._~-]*/)?[a-z0-9][a-z0-9._~-]*@\d+\.\d+\.\d+([-+][0-9A-Za-z.+-]+)?$`)
	pyPinRE  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(\[[A-Za-z0-9,._-]+\])?==\d+(\.\d+)*([.-]?(a|b|rc|post|dev)\d+)?$`)
)

// StdioSpec is what an administrator approved for one stdio server.
type StdioSpec struct {
	ID           string
	Runner       string            // RunContainer or RunHost
	Args         []string          // the command line, split without a shell
	Env          map[string]string // granted secrets
	Network      bool              // the whole network (container runner)
	Hosts        []string          // extra hosts besides the package registry (container runner)
	AllowScripts bool              // let npm run lifecycle scripts while installing
	Dir          string            // host runner: the working directory it is confined to
	Bwrap        string            // host runner: path to bubblewrap, when there is one
}

// ParseCommand splits a command line into arguments. It understands single and double quotes and nothing else: no
// variables, no globbing, no pipes, because no shell is involved.
func ParseCommand(line string) ([]string, error) {
	var args []string
	var cur strings.Builder
	var quote rune
	inArg := false
	for _, r := range line {
		switch {
		case r < ' ' && r != '\t' || r == 0x7f:
			return nil, errors.New("the command has a control character in it")
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inArg = r, true
		case r == ' ' || r == '\t':
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteRune(r)
			inArg = true
		}
	}
	if quote != 0 {
		return nil, errors.New("the command has a quote that is never closed")
	}
	if inArg {
		args = append(args, cur.String())
	}
	if len(args) == 0 {
		return nil, errors.New("the command is empty")
	}
	if len(args) > 32 {
		return nil, errors.New("the command has more than 32 arguments")
	}
	for _, a := range args {
		if len(a) > 400 {
			return nil, errors.New("an argument is longer than 400 characters")
		}
	}
	return args, nil
}

// Launcher says what a command is: "npx", "uvx" or "other", and for a package launcher the package it runs. A package
// must carry an exact version, so that an update is a change someone sees.
func Launcher(args []string) (kind, pkg string, err error) {
	if len(args) == 0 {
		return "", "", errors.New("the command is empty")
	}
	switch filepath.Base(args[0]) {
	case "npx":
		kind = "npx"
	case "uvx":
		kind = "uvx"
	default:
		return "other", "", nil
	}
	rest := args[1:]
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		switch {
		case kind == "uvx" && a == "--from" && i+1 < len(rest):
			pkg = rest[i+1]
			i++
			return kind, pkg, checkPin(kind, pkg)
		case a == "-p" || a == "--package" || a == "--call" || a == "-c":
			return "", "", fmt.Errorf("%s: use the plain form `%s [-y] package@version [arguments]`", a, kind)
		case strings.HasPrefix(a, "-"):
			continue
		default:
			return kind, a, checkPin(kind, a)
		}
	}
	return "", "", fmt.Errorf("%s needs a package to run, such as `%s -y name@1.2.3`", kind, kind)
}

func checkPin(kind, pkg string) error {
	if kind == "npx" {
		if !npmPinRE.MatchString(pkg) {
			return fmt.Errorf("the package %q needs an exact version, such as name@1.2.3 (not latest, a range or a URL)", pkg)
		}
		return nil
	}
	if !pyPinRE.MatchString(pkg) {
		return fmt.Errorf("the package %q needs an exact version, such as name==1.2.3 (not latest, a range or a URL)", pkg)
	}
	return nil
}

// Check refuses a spec that could not be run safely.
func (s StdioSpec) Check() error {
	if !idRE.MatchString(s.ID) {
		return fmt.Errorf("server id %q is not a lowercase slug", s.ID)
	}
	kind, _, err := Launcher(s.Args)
	if err != nil {
		return err
	}
	for k := range s.Env {
		if !envRE.MatchString(k) {
			return fmt.Errorf("%q is not a valid environment variable name", k)
		}
	}
	switch s.Runner {
	case RunContainer:
		if kind == "other" {
			return errors.New("a container runs npx or uvx packages; for another program name an image (a local server) or use the host runner")
		}
		if s.Network && len(s.Hosts) > 0 {
			return errors.New("a server gets either the whole network or a list of hosts, not both")
		}
		if _, err := ParseHosts(s.Hosts); err != nil {
			return err
		}
	case RunHost:
		if s.Dir == "" || !filepath.IsAbs(s.Dir) {
			return errors.New("the host runner needs a working directory")
		}
	default:
		return fmt.Errorf("runner: %q or %q", RunContainer, RunHost)
	}
	return nil
}

// fingerprint changes when anything that decides how the process runs changes, so a live process is replaced.
func (s StdioSpec) fingerprint() string {
	b, _ := json.Marshal(s)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// containerSpec is the docker side of a stdio server. The registry the launcher needs is always reachable, through the
// egress proxy, together with whatever the administrator granted; nothing else is.
func (s StdioSpec) containerSpec() (Spec, error) {
	kind, _, err := Launcher(s.Args)
	if err != nil {
		return Spec{}, err
	}
	sp := Spec{ID: s.ID, Env: s.Env, Volume: "forgeline-mcp-" + s.ID, Cmd: s.Args}
	fixed := []string{"HOME=/cache", "CI=1"}
	var reg []string
	if kind == "npx" {
		sp.Image, reg = NodeImage, npmHosts
		fixed = append(fixed, "npm_config_cache=/cache/npm", "npm_config_update_notifier=false", "npm_config_fund=false", "npm_config_audit=false")
		if !s.AllowScripts {
			fixed = append(fixed, "npm_config_ignore_scripts=true")
		}
	} else {
		sp.Image, reg = UVImage, pyHosts
		sp.Cmd = append([]string{"uvx"}, s.Args[1:]...)
		fixed = append(fixed, "UV_CACHE_DIR=/cache/uv", "UV_TOOL_DIR=/cache/uv-tools", "UV_PYTHON_INSTALL_DIR=/cache/python", "UV_NO_PROGRESS=1")
	}
	sp.FixedEnv = fixed
	if s.Network {
		sp.Network = true
	} else {
		sp.Hosts = append(append([]string(nil), reg...), s.Hosts...)
	}
	return sp, sp.Check()
}

// hostEnv is the whole environment of a host process: a path, a home inside its own directory, and the granted secrets.
// Nothing is inherited, so Forgeline's own settings, tokens and cloud credentials are not in it.
func (s StdioSpec) hostEnv() []string {
	env := []string{"PATH=" + safePath(), "HOME=" + s.Dir, "TMPDIR=" + s.Dir, "LANG=C.UTF-8", "CI=1"}
	if !s.AllowScripts {
		env = append(env, "npm_config_ignore_scripts=true")
	}
	keys := make([]string, 0, len(s.Env))
	for k := range s.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+s.Env[k])
	}
	return env
}

// safePath keeps the directories this process finds programs in, so npx and uvx can be found, and nothing else of its
// environment.
func safePath() string {
	if p := os.Getenv("PATH"); p != "" {
		return p
	}
	return "/usr/local/bin:/usr/bin:/bin"
}

// hostCmd is the command for the host runner, wrapped in bubblewrap when it is installed: the machine's files are
// readable but not writable, only the server's own directory can be written, and processes are separate.
func (s StdioSpec) hostCmd() *exec.Cmd {
	args := s.Args
	if s.Bwrap != "" {
		bw := []string{"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp",
			"--bind", s.Dir, s.Dir, "--chdir", s.Dir, "--unshare-pid", "--unshare-ipc", "--unshare-uts", "--die-with-parent", "--new-session"}
		cmd := exec.Command(s.Bwrap, append(bw, args...)...)
		cmd.Env, cmd.Dir = s.hostEnv(), s.Dir
		return cmd
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env, cmd.Dir = s.hostEnv(), s.Dir
	return cmd
}

// Pool keeps stdio servers running between calls.
type Pool struct {
	R    *Runner
	Idle time.Duration // 0 means 10 minutes
	// StartTimeout bounds the first start, which may be installing a package; 0 means 3 minutes.
	StartTimeout time.Duration

	mu    sync.Mutex
	live  map[string]*liveServer
	reapO sync.Once
	done  chan struct{}
}

type liveServer struct {
	fp   string
	c    *mcp.Client
	stop func()
	last time.Time
	mu   sync.Mutex // one request at a time
}

func (p *Pool) idle() time.Duration {
	if p.Idle > 0 {
		return p.Idle
	}
	return 10 * time.Minute
}

// Tools lists what the server offers, starting it if it is not running.
func (p *Pool) Tools(ctx context.Context, s StdioSpec) ([]mcp.Tool, error) {
	var out []mcp.Tool
	err := p.with(ctx, s, func(c *mcp.Client) error {
		var err error
		out, err = c.Tools(ctx)
		return err
	})
	return out, err
}

// Call runs one tool.
func (p *Pool) Call(ctx context.Context, s StdioSpec, tool string, args map[string]any) (string, error) {
	var text string
	err := p.with(ctx, s, func(c *mcp.Client) error {
		res, err := c.Call(ctx, tool, args)
		if err != nil {
			return err
		}
		if res.IsError {
			return errors.New("the tool reported an error: " + trim(res.Text, 300))
		}
		text = res.Text
		return nil
	})
	if len(text) > p.R.limits().MaxOutput {
		text = text[:p.R.limits().MaxOutput]
	}
	return text, err
}

func trim(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// with runs fn against the server's process. If the process has died since the last call it is started again once.
func (p *Pool) with(ctx context.Context, s StdioSpec, fn func(*mcp.Client) error) error {
	if err := s.Check(); err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		ls, err := p.get(ctx, s)
		if err != nil {
			return err
		}
		ls.mu.Lock()
		err = fn(ls.c)
		ls.last = time.Now()
		ls.mu.Unlock()
		if err == nil || attempt > 0 || ctx.Err() != nil || !strings.Contains(err.Error(), "the MCP server stopped") {
			return err
		}
		p.Stop(s.ID) // it died: drop it and try once more with a fresh one
	}
}

func (p *Pool) get(ctx context.Context, s StdioSpec) (*liveServer, error) {
	fp := s.fingerprint()
	p.mu.Lock()
	if p.live == nil {
		p.live = map[string]*liveServer{}
	}
	if ls := p.live[s.ID]; ls != nil && ls.fp == fp {
		p.mu.Unlock()
		return ls, nil
	}
	old := p.live[s.ID]
	delete(p.live, s.ID)
	p.mu.Unlock()
	if old != nil {
		old.stop()
	}
	p.startReaper()
	st := p.StartTimeout
	if st == 0 {
		st = 3 * time.Minute
	}
	sctx, cancel := context.WithTimeout(ctx, st)
	defer cancel()
	c, stop, err := p.start(sctx, s)
	if err != nil {
		return nil, err
	}
	ls := &liveServer{fp: fp, c: c, stop: stop, last: time.Now()}
	p.mu.Lock()
	if cur := p.live[s.ID]; cur != nil { // another call started one first
		p.mu.Unlock()
		stop()
		return cur, nil
	}
	p.live[s.ID] = ls
	p.mu.Unlock()
	return ls, nil
}

func (p *Pool) start(ctx context.Context, s StdioSpec) (*mcp.Client, func(), error) {
	if s.Runner == RunHost {
		if err := os.MkdirAll(s.Dir, 0o700); err != nil {
			return nil, nil, fmt.Errorf("could not create the server's directory: %w", err)
		}
		c, err := mcp.Start(ctx, s.hostCmd())
		if err != nil {
			return nil, nil, fmt.Errorf("the server did not start: %w", err)
		}
		return c, c.Close, nil
	}
	r := p.R
	sp, err := s.containerSpec()
	if err != nil {
		return nil, nil, err
	}
	if err := r.Ensure(ctx, sp.Image); err != nil {
		return nil, nil, err
	}
	if err := r.ensureVolume(ctx, sp); err != nil {
		return nil, nil, err
	}
	b := make([]byte, 6)
	rand.Read(b)
	name := "forgeline-mcp-" + hex.EncodeToString(b)
	l := r.limits()
	l.Memory, l.Pids = "1g", 256 // a package manager needs more room than a plugin's one call
	netName, proxyEnv, hidden := "", []string(nil), []string(nil)
	var eg *egress
	if len(sp.Hosts) > 0 {
		if eg, err = r.startEgress(ctx, sp); err != nil {
			return nil, nil, err
		}
		netName, proxyEnv, hidden = eg.network, eg.env, eg.hidden
	}
	cmd := exec.Command(r.Docker, argv(sp, l, name, netName, proxyEnv)...)
	cmd.Env = append(append(cleanEnv(sp.Env), hidden...), r.ExtraEnv...)
	c, err := mcp.Start(ctx, cmd)
	if err != nil {
		r.kill(name)
		if eg != nil {
			eg.stop()
		}
		return nil, nil, fmt.Errorf("the server did not start: %w", err)
	}
	return c, func() {
		c.Close()
		r.kill(name)
		if eg != nil {
			eg.stop()
		}
	}, nil
}

// ensureVolume creates the server's cache volume and hands it to the unprivileged user the server runs as.
func (r *Runner) ensureVolume(ctx context.Context, sp Spec) error {
	if out, err := r.docker(ctx, "volume", "inspect", sp.Volume); err == nil && len(out) > 0 {
		return nil
	}
	if out, err := r.docker(ctx, "volume", "create", "--label", "forgeline.mcp=1", sp.Volume); err != nil {
		return fmt.Errorf("could not create the cache volume: %s", strings.TrimSpace(string(out)))
	}
	out, err := r.docker(ctx, "run", "--rm", "--network", "none", "--user", "0", "--cap-drop", "ALL", "--cap-add", "CHOWN",
		"--security-opt", "no-new-privileges", "--read-only", "--pull", "never", "-v", sp.Volume+":/cache",
		"--entrypoint", "chown", sp.Image, "65534:65534", "/cache")
	if err != nil {
		return fmt.Errorf("could not prepare the cache volume: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// Stop ends a server's process, if it is running.
func (p *Pool) Stop(id string) {
	p.mu.Lock()
	ls := p.live[id]
	delete(p.live, id)
	p.mu.Unlock()
	if ls != nil {
		ls.stop()
	}
}

// Remove stops a server and deletes its cache volume.
func (p *Pool) Remove(ctx context.Context, id string) {
	p.Stop(id)
	if p.R != nil {
		p.R.docker(ctx, "volume", "rm", "-f", "forgeline-mcp-"+id)
	}
}

// Close stops every server and the reaper.
func (p *Pool) Close() {
	p.mu.Lock()
	all := p.live
	p.live = nil
	if p.done != nil {
		close(p.done)
		p.done = nil
	}
	p.mu.Unlock()
	for _, ls := range all {
		ls.stop()
	}
}

func (p *Pool) startReaper() {
	p.reapO.Do(func() {
		p.mu.Lock()
		p.done = make(chan struct{})
		done := p.done
		p.mu.Unlock()
		every := p.idle() / 4
		if every > time.Minute {
			every = time.Minute
		}
		go func() {
			t := time.NewTicker(every)
			defer t.Stop()
			for {
				select {
				case <-done:
					return
				case <-t.C:
					p.reap()
				}
			}
		}()
	})
}

func (p *Pool) reap() {
	var gone []*liveServer
	p.mu.Lock()
	for id, ls := range p.live {
		if ls.mu.TryLock() {
			if time.Since(ls.last) > p.idle() {
				gone = append(gone, ls)
				delete(p.live, id)
			}
			ls.mu.Unlock()
		}
	}
	p.mu.Unlock()
	for _, ls := range gone {
		ls.stop()
	}
}
