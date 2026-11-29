package plugin

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func goodSource() ToolSource {
	return ToolSource{Base: "python:3-alpine", Files: []ToolFile{{Path: "main.py", Content: "print(1)"}}, Run: []string{"python", "main.py"}}
}

func TestToolSourceCheck(t *testing.T) {
	if err := goodSource().Check(); err != nil {
		t.Fatal(err)
	}
	for _, base := range []string{"alpine", "ghcr.io/org/img:1.2", "python@sha256:" + strings.Repeat("a", 64), "sha256:" + strings.Repeat("0", 64)} {
		s := goodSource()
		s.Base = base
		if err := s.Check(); err != nil {
			t.Errorf("base %q: %v", base, err)
		}
	}
	many := make([]ToolFile, maxToolFiles+1)
	for i := range many {
		many[i] = ToolFile{Path: "f" + strconv.Itoa(i)}
	}
	file := func(paths ...string) (l []ToolFile) {
		for _, p := range paths {
			l = append(l, ToolFile{Path: p, Content: "x"})
		}
		return l
	}
	big := func(n, size int) (l []ToolFile) {
		for i := range n {
			l = append(l, ToolFile{Path: "f" + strconv.Itoa(i), Content: strings.Repeat("x", size)})
		}
		return l
	}
	for name, change := range map[string]func(*ToolSource){
		"no base":             func(s *ToolSource) { s.Base = "" },
		"base as an option":   func(s *ToolSource) { s.Base = "--privileged" },
		"base with a space":   func(s *ToolSource) { s.Base = "alpine --privileged" },
		"base in capitals":    func(s *ToolSource) { s.Base = "Alpine" },
		"no files":            func(s *ToolSource) { s.Files = nil },
		"too many files":      func(s *ToolSource) { s.Files = many },
		"an absolute path":    func(s *ToolSource) { s.Files = file("/etc/passwd") },
		"a path going up":     func(s *ToolSource) { s.Files = file("a/../../etc/passwd") },
		"a path up at once":   func(s *ToolSource) { s.Files = file("../x") },
		"a hidden file":       func(s *ToolSource) { s.Files = file(".npmrc") },
		"a doubled slash":     func(s *ToolSource) { s.Files = file("a//b") },
		"the same file twice": func(s *ToolSource) { s.Files = file("a", "a") },
		"a file and a folder": func(s *ToolSource) { s.Files = file("a/b/c", "a") },
		"a long file":         func(s *ToolSource) { s.Files = big(1, maxToolFile+1) },
		"too much altogether": func(s *ToolSource) { s.Files = big(5, maxToolFile) },
		"a long install":      func(s *ToolSource) { s.Install = strings.Repeat("x", maxToolInstall+1) },
		"no command":          func(s *ToolSource) { s.Run = nil },
		"an empty command":    func(s *ToolSource) { s.Run = []string{""} },
		"an option first":     func(s *ToolSource) { s.Run = []string{"--privileged"} },
		"too many arguments":  func(s *ToolSource) { s.Run = slices.Repeat([]string{"a"}, maxToolRunArgs+1) },
		"a long argument":     func(s *ToolSource) { s.Run = []string{"a", strings.Repeat("x", maxToolRunArg+1)} },
		"a zero byte":         func(s *ToolSource) { s.Run = []string{"a", "b\x00"} },
	} {
		s := goodSource()
		change(&s)
		if s.Check() == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestToolArchive(t *testing.T) {
	b, err := toolArchive([]ToolFile{{Path: "src/pkg/a.go", Content: "package a"}, {Path: "src/b.txt", Content: "b"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	r := tar.NewReader(bytes.NewReader(b))
	for {
		h, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(r)
		got = append(got, h.Name+" "+strconv.FormatInt(h.Mode, 8)+" "+string(body))
	}
	want := []string{"tool/ 755 ", "tool/src/ 755 ", "tool/src/pkg/ 755 ", "tool/src/pkg/a.go 644 package a", "tool/src/b.txt 644 b"}
	if !slices.Equal(got, want) {
		t.Errorf("archive:\n got %q\nwant %q", got, want)
	}
}

// The two docker command lines are fixed here, flag by flag.
func TestToolCommandLines(t *testing.T) {
	base := "python@sha256:" + strings.Repeat("a", 64)
	got := strings.Join(buildArgv("b1", "net1", []string{"HTTPS_PROXY"}, base, "pip install x", BuildLimits), " ")
	want := "create --name b1 --pull never --cap-drop ALL --cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER --cap-add SETGID --cap-add SETUID --security-opt no-new-privileges --init --pids-limit 256 --memory 1g --cpus 1 --user 0:0 --workdir /tool --network net1 -e HTTPS_PROXY --entrypoint sh " + base + " -c pip install x"
	if got != want {
		t.Errorf("build:\n got %s\nwant %s", got, want)
	}
	if got := strings.Join(buildArgv("b1", "", nil, base, "", BuildLimits), " "); !strings.Contains(got, "--network none ") || !strings.HasSuffix(got, "-c true") {
		t.Errorf("a build with no registries and nothing to install: %s", got)
	}
	image := "sha256:" + strings.Repeat("b", 64)
	got = strings.Join(toolArgv(Spec{ID: "t", Image: image, Env: map[string]string{"API_KEY": "secret"}}, DefaultLimits, "c1", "", nil, []string{"python", "main.py"}), " ")
	want = "run --rm -i --name c1 --read-only --cap-drop ALL --security-opt no-new-privileges --init --pids-limit 64 --memory 256m --cpus 0.5 --tmpfs /tmp:rw,noexec,nosuid,size=16m --pull never --user 65534:65534 --network none -e API_KEY --workdir /tool --entrypoint python " + image + " main.py"
	if got != want {
		t.Errorf("run:\n got %s\nwant %s", got, want)
	}
}

func TestRunToolRefusesWhatForgelineDidNotBuild(t *testing.T) {
	r := &Runner{Docker: "false"}
	image := "sha256:" + strings.Repeat("b", 64)
	for name, c := range map[string]struct {
		s   Spec
		cmd []string
	}{
		"an image by name":     {Spec{ID: "t", Image: "python@" + image}, []string{"x"}},
		"the whole network":    {Spec{ID: "t", Image: image, Network: true}, []string{"x"}},
		"the image's own user": {Spec{ID: "t", Image: image, ImageUser: true}, []string{"x"}},
		"no command":           {Spec{ID: "t", Image: image}, nil},
		"an option as command": {Spec{ID: "t", Image: image}, []string{"--privileged"}},
	} {
		if _, err := r.RunTool(context.Background(), c.s, c.cmd, nil); err == nil || strings.Contains(err.Error(), "the tool failed") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestKeptOutput(t *testing.T) {
	h, tl := &headBuffer{max: 5}, &tailBuffer{max: 5}
	for _, s := range []string{"abc", "defg", "hi"} {
		h.Write([]byte(s))
		tl.Write([]byte(s))
	}
	if h.String() != "abcde" || !h.cut || tl.String() != "efghi" {
		t.Errorf("head %q (cut %v), tail %q", h.String(), h.cut, tl.String())
	}
}

// TestRealToolBuild builds and runs a tool in a real Docker, without leaving this machine: the "registry" is a server
// here, reached through the egress proxy under a made-up name. It needs the image python:3-alpine locally.
func TestRealToolBuild(t *testing.T) {
	if os.Getenv("FORGELINE_TEST_DOCKER") == "" {
		t.Skip("set FORGELINE_TEST_DOCKER=1 to build a tool with a real Docker")
	}
	registry := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "def double(n):\n    return n * 2\n") }))
	defer registry.Close()
	_, port, _ := net.SplitHostPort(registry.Listener.Addr().String())
	r := &Runner{Docker: "docker", Limits: Limits{Timeout: 60 * time.Second}, allowPrivate: true,
		testResolve: func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }}
	ctx := context.Background()
	fetch := func(host string) string {
		return `python -c "import urllib.request; open('lib.py','wb').write(urllib.request.urlopen('http://` + host + `:` + port + `/lib.py', timeout=15).read())"`
	}
	src := ToolSource{Base: "python:3-alpine", Run: []string{"python", "main.py"}, Install: fetch("registry.test"), Files: []ToolFile{{Path: "main.py", Content: `
import json, os, sys, socket, urllib.request, lib
n = json.load(sys.stdin)["n"]
try:
    open('/tool/x', 'w'); writable = True
except OSError:
    writable = False
try:
    socket.create_connection(("1.1.1.1", 443), timeout=3); online = True
except OSError:
    online = False
print(json.dumps({"double": lib.double(n), "uid": os.getuid(), "writable": writable, "online": online, "proxy": os.environ.get("HTTP_PROXY", "")}))
`}}}
	if _, err := r.Build(ctx, "real", src, []string{"other.test:" + port}); err == nil {
		t.Error("the build reached a host it was not allowed")
	}
	res, err := r.Build(ctx, "real", src, []string{"registry.test:" + port})
	if err != nil {
		t.Fatalf("build: %v\n%s", err, res.Log)
	}
	defer r.docker(ctx, "image", "rm", res.Image)
	if !strings.Contains(res.Base, "sha256:") {
		t.Errorf("the base is not pinned: %q", res.Base)
	}
	cfg, _ := r.docker(ctx, "image", "inspect", "--format", "{{json .Config}}", res.Image)
	if strings.Contains(string(cfg), "forgeline:") {
		t.Errorf("the saved image keeps the proxy credential: %s", cfg)
	}
	out, err := r.RunTool(ctx, Spec{ID: "real", Image: res.Image}, src.Run, []byte(`{"n":21}`))
	if want := `{"double": 42, "uid": 65534, "writable": false, "online": false, "proxy": ""}`; err != nil || strings.TrimSpace(out) != want {
		t.Errorf("run = %q, %v", out, err)
	}
	if _, err := r.RunTool(ctx, Spec{ID: "real", Image: res.Image}, []string{"python", "-c", "raise SystemExit('boom')"}, nil); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("a failing tool: %v", err)
	}
	if _, err := r.Build(ctx, "real", ToolSource{Base: "python:3-alpine", Run: []string{"true"}, Install: "echo reason; exit 3", Files: src.Files}, nil); err == nil {
		t.Error("a failed install was accepted")
	}
	left, _ := r.docker(ctx, "ps", "-a", "--filter", "name=forgeline-build-", "--filter", "name=forgeline-tool-", "--format", "{{.Names}}")
	nets, _ := r.docker(ctx, "network", "ls", "--filter", "label="+sweepLabel, "--format", "{{.Name}}")
	if strings.TrimSpace(string(left))+strings.TrimSpace(string(nets)) != "" {
		t.Errorf("left behind: %s %s", left, nets)
	}
}
