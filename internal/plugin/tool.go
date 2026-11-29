package plugin

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"strings"
	"time"
)

// Tools Forgeline builds itself (design note 055): a few source files, a base image, a command that installs the
// libraries and a command that runs. The install runs once, in a container of its own with no secrets and no volumes,
// whose only route out is the egress proxy to the registries it was allowed; the result is saved as an image, and only
// that image is ever run.

// ToolSource is what a tool is built from.
type ToolSource struct {
	Base    string     `json:"base"` // an image: name[:tag] or name@sha256:digest; it is pinned before it is used
	Files   []ToolFile `json:"files"`
	Install string     `json:"install,omitempty"` // a shell command run in the build, in /tool
	Run     []string   `json:"run"`               // the program and its arguments, run in /tool
}

// ToolFile is one source file, placed under /tool.
type ToolFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

const (
	maxToolFiles    = 16
	maxToolFile     = 32 << 10 // a person reads these before approving them
	maxToolSource   = 128 << 10
	maxToolInstall  = 4000
	maxToolRunArgs  = 16
	maxToolRunArg   = 400
	maxToolBuildLog = 32 << 10
)

var (
	toolBaseRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]{0,200}(:[A-Za-z0-9_][A-Za-z0-9._-]{0,127})?(@sha256:[0-9a-f]{64})?$|^sha256:[0-9a-f]{64}$`)
	toolPathRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,80}(/[A-Za-z0-9_][A-Za-z0-9._-]{0,80}){0,5}$`)
	imageIDRE  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// Check refuses a source that could not be built or read.
func (s ToolSource) Check() error {
	if !toolBaseRE.MatchString(s.Base) {
		return errors.New("base: name an image, such as python:3.14-alpine or name@sha256:...")
	}
	if len(s.Files) == 0 || len(s.Files) > maxToolFiles {
		return fmt.Errorf("files: 1 to %d", maxToolFiles)
	}
	total, seen := 0, map[string]bool{}
	for i, f := range s.Files {
		// Every part starts with a letter, digit or underscore, so a path cannot be absolute or go up.
		if !toolPathRE.MatchString(f.Path) {
			return fmt.Errorf("files[%d].path: a relative path of letters, digits, dots, hyphens and underscores, such as main.py or src/main.go", i)
		}
		if seen[f.Path] {
			return fmt.Errorf("files[%d].path: %s is listed twice", i, f.Path)
		}
		seen[f.Path] = true
		if len(f.Content) > maxToolFile {
			return fmt.Errorf("files[%d]: at most %d bytes, so a person can read it", i, maxToolFile)
		}
		total += len(f.Content)
	}
	for p := range seen {
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			if seen[d] {
				return fmt.Errorf("files: %s is both a file and a folder", d)
			}
		}
	}
	if total > maxToolSource {
		return fmt.Errorf("files: at most %d bytes altogether", maxToolSource)
	}
	if len(s.Install) > maxToolInstall {
		return fmt.Errorf("install: at most %d characters", maxToolInstall)
	}
	if len(s.Run) == 0 || len(s.Run) > maxToolRunArgs || s.Run[0] == "" || strings.HasPrefix(s.Run[0], "-") {
		return fmt.Errorf("run: the program and its arguments, 1 to %d of them", maxToolRunArgs)
	}
	for i, a := range s.Run {
		if len(a) > maxToolRunArg || strings.ContainsRune(a, 0) {
			return fmt.Errorf("run[%d]: at most %d characters", i, maxToolRunArg)
		}
	}
	return nil
}

// BuildLimits bound one build.
var BuildLimits = Limits{Memory: "1g", CPUs: "1", Pids: 256, Timeout: 10 * time.Minute}

// BuildResult is the image a source became. Log is the end of what the install printed.
type BuildResult struct {
	Image string `json:"image"` // sha256:<id>
	Base  string `json:"base"`  // the base image as it was pinned
	Log   string `json:"log,omitempty"`
}

func randomName(prefix string) string {
	b := make([]byte, 6)
	rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// Pin makes sure the base image is here and returns it by content: name@sha256:digest, or the id of a local image.
func (r *Runner) Pin(ctx context.Context, base string) (string, error) {
	if !toolBaseRE.MatchString(base) {
		return "", errors.New("base: not an image name")
	}
	inspect := func() (string, error) {
		out, err := r.docker(ctx, "image", "inspect", "--format", "{{if .RepoDigests}}{{index .RepoDigests 0}}{{else}}{{.Id}}{{end}}", base)
		return strings.TrimSpace(string(out)), err
	}
	got, err := inspect()
	if err != nil {
		if out, perr := r.docker(ctx, "pull", "--quiet", base); perr != nil {
			return "", fmt.Errorf("could not pull the base image %s: %s", base, tail(string(out), 400))
		}
		if got, err = inspect(); err != nil {
			return "", fmt.Errorf("could not read the base image %s", base)
		}
	}
	if !imageRE.MatchString(got) {
		return "", fmt.Errorf("could not pin the base image %s", base)
	}
	return got, nil
}

// buildArgv is the docker command that creates the build container. It installs as root, with only the capabilities a
// package manager needs to place files.
func buildArgv(name, network string, proxyEnv []string, base, install string, l Limits) []string {
	a := []string{"create", "--name", name, "--pull", "never",
		"--cap-drop", "ALL", "--cap-add", "CHOWN", "--cap-add", "DAC_OVERRIDE", "--cap-add", "FOWNER", "--cap-add", "SETGID", "--cap-add", "SETUID",
		"--security-opt", "no-new-privileges", "--init",
		"--pids-limit", fmt.Sprint(l.Pids), "--memory", l.Memory, "--cpus", l.CPUs,
		"--user", "0:0", "--workdir", "/tool"}
	if network == "" {
		network = "none"
	}
	a = append(a, "--network", network)
	for _, e := range proxyEnv {
		a = append(a, "-e", e)
	}
	if install == "" {
		install = "true"
	}
	return append(a, "--entrypoint", "sh", base, "-c", install)
}

// toolArchive is the source as a tar of /tool, readable by the user the tool runs as.
func toolArchive(files []ToolFile) ([]byte, error) {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	made := map[string]bool{}
	var dir func(string) error
	dir = func(d string) error {
		if d == "." || made[d] {
			return nil
		}
		if err := dir(path.Dir(d)); err != nil {
			return err
		}
		made[d] = true
		return w.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: d + "/", Mode: 0o755})
	}
	for _, f := range files {
		name := "tool/" + f.Path
		if err := dir(path.Dir(name)); err != nil {
			return nil, err
		}
		if err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(f.Content))}); err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(f.Content)); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Build installs a tool's libraries and saves the result as an image. hosts are the registries the install may reach;
// with none it has no network. id names the tool in the egress report.
func (r *Runner) Build(ctx context.Context, id string, src ToolSource, hosts []string) (BuildResult, error) {
	res := BuildResult{}
	if err := src.Check(); err != nil {
		return res, err
	}
	if !idRE.MatchString(id) {
		return res, fmt.Errorf("tool id %q is not a lowercase slug", id)
	}
	if _, err := ParseHosts(hosts); err != nil {
		return res, err
	}
	archive, err := toolArchive(src.Files)
	if err != nil {
		return res, err
	}
	defer r.lock("build:" + id)()
	ctx, cancel := context.WithTimeout(ctx, BuildLimits.Timeout)
	defer cancel()
	if res.Base, err = r.Pin(ctx, src.Base); err != nil {
		return res, err
	}
	name := randomName("forgeline-build-")
	network, proxyEnv, hidden := "", []string(nil), []string(nil)
	if len(hosts) > 0 {
		eg, err := r.startEgress(ctx, Spec{ID: id, Image: res.Base, Hosts: hosts})
		if err != nil {
			return res, err
		}
		defer eg.stop() // after the container is removed: deferred calls run last first
		network, proxyEnv, hidden = eg.network, eg.env, eg.hidden
	}
	defer r.kill(name)
	run := func(stdin []byte, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, r.Docker, args...)
		cmd.Env = append(append(cleanEnv(nil), hidden...), r.ExtraEnv...)
		if stdin != nil {
			cmd.Stdin = bytes.NewReader(stdin)
		}
		out := &tailBuffer{max: maxToolBuildLog}
		cmd.Stdout, cmd.Stderr = out, out
		cmd.WaitDelay = 5 * time.Second
		err := cmd.Run()
		return out.String(), err
	}
	if out, err := run(nil, buildArgv(name, network, proxyEnv, res.Base, src.Install, BuildLimits)...); err != nil {
		return res, fmt.Errorf("could not create the build container: %s", tail(out, 600))
	}
	if out, err := run(archive, "cp", "-", name+":/"); err != nil {
		return res, fmt.Errorf("could not copy the source into the build: %s", tail(out, 600))
	}
	out, err := run(nil, "start", "--attach", name)
	res.Log = out
	if err != nil {
		if ctx.Err() != nil {
			return res, fmt.Errorf("the build took longer than %s", BuildLimits.Timeout)
		}
		return res, errors.New("the install command failed; its output is in the build log")
	}
	// The saved image keeps neither the build's command nor the proxy address and its credential.
	commit := []string{"commit", "--change", "ENTRYPOINT []", "--change", "CMD []"}
	for _, v := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		commit = append(commit, "--change", "ENV "+v+`=""`)
	}
	cmd := exec.CommandContext(ctx, r.Docker, append(commit, name)...)
	cmd.Env = append(cleanEnv(nil), r.ExtraEnv...)
	id64, err := cmd.Output()
	if err != nil || !imageIDRE.MatchString(strings.TrimSpace(string(id64))) {
		return res, errors.New("could not save the built image")
	}
	res.Image = strings.TrimSpace(string(id64))
	return res, nil
}

// toolArgv is the docker command for one call of a built tool: a plugin's limits, the tool's own command.
func toolArgv(s Spec, l Limits, name, network string, proxyEnv, command []string) []string {
	a := argv(s, l, name, network, proxyEnv)
	image := a[len(a)-1]
	a = append(a[:len(a)-1], "--workdir", "/tool", "--entrypoint", command[0], image)
	return append(a, command[1:]...)
}

// RunTool calls a built tool once: input on its standard input, its standard output back. What it may reach is the
// spec's host list, or nothing; the whole network is never given to a tool.
func (r *Runner) RunTool(ctx context.Context, s Spec, command []string, input []byte) (string, error) {
	if err := s.Check(); err != nil {
		return "", err
	}
	if !imageIDRE.MatchString(s.Image) {
		return "", errors.New("a tool runs only as an image Forgeline built")
	}
	if s.Network || s.ImageUser {
		return "", errors.New("a tool gets named hosts or no network, and never the image's own user")
	}
	if len(command) == 0 || command[0] == "" || strings.HasPrefix(command[0], "-") {
		return "", errors.New("the tool has no command to run")
	}
	l := r.limits()
	defer r.lock(s.ID)()
	ctx, cancel := context.WithTimeout(ctx, l.Timeout)
	defer cancel()
	name := randomName("forgeline-tool-")
	network, proxyEnv, hidden := "", []string(nil), []string(nil)
	if len(s.Hosts) > 0 {
		eg, err := r.startEgress(ctx, s)
		if err != nil {
			return "", err
		}
		defer eg.stop()
		network, proxyEnv, hidden = eg.network, eg.env, eg.hidden
	}
	defer r.kill(name)
	cmd := exec.CommandContext(ctx, r.Docker, toolArgv(s, l, name, network, proxyEnv, command)...)
	cmd.Env = append(append(cleanEnv(s.Env), hidden...), r.ExtraEnv...)
	cmd.Stdin = bytes.NewReader(input)
	out, errs := &headBuffer{max: l.MaxOutput}, &tailBuffer{max: 4 << 10}
	cmd.Stdout, cmd.Stderr = out, errs
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("the tool took longer than %s", l.Timeout)
		}
		return "", fmt.Errorf("the tool failed (%v): %s", err, tail(errs.String(), 1500))
	}
	if out.cut {
		return out.String() + "\n[output cut]", nil
	}
	return out.String(), nil
}

func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		s = "…" + strings.ToValidUTF8(s[len(s)-n:], "")
	}
	return s
}

// headBuffer keeps the first max bytes written to it.
type headBuffer struct {
	b   []byte
	max int
	cut bool
}

func (h *headBuffer) Write(p []byte) (int, error) {
	if room := h.max - len(h.b); len(p) > room {
		h.b, h.cut = append(h.b, p[:max(room, 0)]...), true
	} else {
		h.b = append(h.b, p...)
	}
	return len(p), nil
}

func (h *headBuffer) String() string { return strings.ToValidUTF8(string(h.b), "") }

// tailBuffer keeps the last max bytes written to it. It is safe as both outputs of one command, which exec writes from
// one goroutine when they are the same value.
type tailBuffer struct {
	b   []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append(t.b[:0], t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return strings.ToValidUTF8(string(t.b), "") }

// RemoveImage removes an image Forgeline built. One that is already gone is not an error.
func (r *Runner) RemoveImage(ctx context.Context, image string) error {
	if !imageIDRE.MatchString(image) {
		return errors.New("only an image Forgeline built is removed")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if out, err := r.docker(ctx, "image", "rm", image); err != nil && !strings.Contains(string(out), "No such image") {
		return fmt.Errorf("could not remove the image: %s", tail(string(out), 300))
	}
	return nil
}
