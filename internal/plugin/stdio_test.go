package plugin

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestParseCommand(t *testing.T) {
	for _, c := range []struct {
		in   string
		want string // arguments joined by "|"; "" means an error
	}{
		{"npx -y @scope/pkg@1.2.3", "npx|-y|@scope/pkg@1.2.3"},
		{`uvx pkg==1.0.0 --flag "two words" 'x y'`, "uvx|pkg==1.0.0|--flag|two words|x y"},
		{"npx  a@1.0.0 ''", "npx|a@1.0.0|"},
		{"", ""},
		{"npx 'a", ""},
		{"npx a\x00b", ""},
		{"npx a\nb", ""},
	} {
		got, err := ParseCommand(c.in)
		if (err == nil) != (c.want != "") || err == nil && strings.Join(got, "|") != c.want {
			t.Errorf("ParseCommand(%q) = %q, %v; want %q", c.in, got, err, c.want)
		}
	}
}

func TestLauncherNeedsAnExactVersion(t *testing.T) {
	for _, c := range []struct {
		line, kind, pkg string
		ok              bool
	}{
		{"npx -y @modelcontextprotocol/server-github@2025.4.8", "npx", "@modelcontextprotocol/server-github@2025.4.8", true},
		{"npx --yes pkg@1.2.3-beta.1 --stdio", "npx", "pkg@1.2.3-beta.1", true},
		{"npx -y pkg", "", "", false},
		{"npx -y pkg@latest", "", "", false},
		{"npx -y pkg@^1.2.0", "", "", false},
		{"npx -y pkg@1", "", "", false},
		{"npx -y github:evil/pkg", "", "", false},
		{"npx -y https://example.com/x.tgz", "", "", false},
		{"npx -p evil@1.0.0 other", "", "", false},
		{"npx -y", "", "", false},
		{"uvx mcp-server-time==1.2.0", "uvx", "mcp-server-time==1.2.0", true},
		{"uvx --from mcp-server-time==1.2.0 mcp-server-time", "uvx", "mcp-server-time==1.2.0", true},
		{"uvx mcp-server-time", "", "", false},
		{"uvx mcp-server-time>=1", "", "", false},
		{"uvx git+https://example.com/x.git", "", "", false},
		{"python -m thing", "other", "", true},
	} {
		args, err := ParseCommand(c.line)
		if err != nil {
			t.Fatal(err)
		}
		kind, pkg, err := Launcher(args)
		if (err == nil) != c.ok || err == nil && (kind != c.kind || pkg != c.pkg) {
			t.Errorf("Launcher(%q) = %q %q, %v; want %q %q ok=%v", c.line, kind, pkg, err, c.kind, c.pkg, c.ok)
		}
	}
}

func TestStdioCheck(t *testing.T) {
	ok := StdioSpec{ID: "gh", Runner: RunContainer, Args: []string{"npx", "-y", "a@1.0.0"}}
	bad := map[string]StdioSpec{
		"floating":               {ID: "gh", Runner: RunContainer, Args: []string{"npx", "-y", "a"}},
		"other in a container":   {ID: "gh", Runner: RunContainer, Args: []string{"python", "-m", "x"}},
		"both network and hosts": {ID: "gh", Runner: RunContainer, Args: ok.Args, Network: true, Hosts: []string{"a.example"}},
		"bad runner":             {ID: "gh", Runner: "vm", Args: ok.Args},
		"host without a dir":     {ID: "gh", Runner: RunHost, Args: ok.Args},
		"bad id":                 {ID: "Gh", Runner: RunContainer, Args: ok.Args},
		"bad env":                {ID: "gh", Runner: RunContainer, Args: ok.Args, Env: map[string]string{"x=y": "1"}},
	}
	if err := ok.Check(); err != nil {
		t.Fatal(err)
	}
	for name, s := range bad {
		if s.Check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestContainerSpecIsConfinedToTheRegistry(t *testing.T) {
	sp, err := StdioSpec{ID: "gh", Runner: RunContainer, Args: []string{"npx", "-y", "a@1.0.0"}, Hosts: []string{"api.example.com"}}.containerSpec()
	if err != nil {
		t.Fatal(err)
	}
	if sp.Image != NodeImage || sp.Network || strings.Join(sp.Hosts, ",") != "registry.npmjs.org,api.example.com" {
		t.Fatalf("%+v", sp)
	}
	if !strings.Contains(strings.Join(sp.FixedEnv, " "), "npm_config_ignore_scripts=true") {
		t.Fatalf("install scripts are not off: %v", sp.FixedEnv)
	}
	sp, _ = StdioSpec{ID: "gh", Runner: RunContainer, Args: []string{"npx", "-y", "a@1.0.0"}, AllowScripts: true}.containerSpec()
	if strings.Contains(strings.Join(sp.FixedEnv, " "), "ignore_scripts") {
		t.Fatal("scripts were not allowed but are off")
	}
	sp, _ = StdioSpec{ID: "t", Runner: RunContainer, Args: []string{"uvx", "x==1.0"}}.containerSpec()
	if sp.Image != UVImage || strings.Join(sp.Hosts, ",") != "pypi.org,files.pythonhosted.org" || sp.Cmd[0] != "uvx" {
		t.Fatalf("%+v", sp)
	}
	sp, _ = StdioSpec{ID: "t", Runner: RunContainer, Args: []string{"uvx", "x==1.0"}, Network: true}.containerSpec()
	if !sp.Network || len(sp.Hosts) != 0 {
		t.Fatalf("whole network: %+v", sp)
	}
}

func TestContainerStdioRunsLockedDownAndIsKeptBetweenCalls(t *testing.T) {
	r, log := runner(t, "")
	r.Limits.Timeout = 5 * time.Second
	p := &Pool{R: r, Idle: time.Minute}
	defer p.Close()
	s := StdioSpec{ID: "gh", Runner: RunContainer, Args: []string{"npx", "-y", "a@1.0.0"}, Network: true, Env: map[string]string{"API_KEY": "s3cret"}}
	for i := 0; i < 2; i++ {
		out, err := p.Call(context.Background(), s, "echo", nil)
		if err != nil || out != "hello" {
			t.Fatalf("call %d: %q %v", i, out, err)
		}
	}
	b, _ := os.ReadFile(log)
	if n := strings.Count(string(b), `"--name"`); n != 1 {
		t.Fatalf("started %d containers for two calls:\n%s", n, b)
	}
	var argv []string
	var secret, leak string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, `"--name"`) {
			var rec struct {
				Argv         []string
				Secret, Leak string
			}
			if err := json.Unmarshal([]byte(l), &rec); err != nil {
				t.Fatal(err)
			}
			argv, secret, leak = rec.Argv, rec.Secret, rec.Leak
		}
	}
	if secret != "s3cret" || leak != "" {
		t.Fatalf("secret %q leak %q", secret, leak)
	}
	line := strings.Join(argv, " ")
	for _, w := range []string{"--read-only", "--cap-drop ALL", "no-new-privileges", "--user 65534:65534", "-v forgeline-mcp-gh:/cache",
		"-e npm_config_ignore_scripts=true", NodeImage + " npx -y a@1.0.0"} {
		if !strings.Contains(line, w) {
			t.Errorf("missing %q in %s", w, line)
		}
	}
	if strings.Contains(line, "s3cret") {
		t.Fatal("secret on the command line")
	}
	if !strings.Contains(string(b), "VOL volume create") || !strings.Contains(string(b), "VOL run") {
		t.Fatalf("cache volume not created and handed over:\n%s", b)
	}
}

func TestChangedSpecReplacesTheProcessAndIdleOnesStop(t *testing.T) {
	r, log := runner(t, "")
	p := &Pool{R: r, Idle: 150 * time.Millisecond}
	defer p.Close()
	s := StdioSpec{ID: "gh", Runner: RunContainer, Args: []string{"npx", "-y", "a@1.0.0"}, Network: true}
	if _, err := p.Tools(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	s.Args = []string{"npx", "-y", "a@1.0.1"}
	if _, err := p.Tools(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(log)
	if n := strings.Count(string(b), `"--name"`); n != 2 {
		t.Fatalf("a new version should start a new process, got %d starts", n)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		p.mu.Lock()
		n := len(p.live)
		p.mu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("an idle server was not stopped")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestHostRunnerGetsOnlyItsOwnEnvironment(t *testing.T) {
	t.Setenv("FORGELINE_TOKEN", "server-secret")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "cloud-secret")
	dir := t.TempDir() + "/srv"
	p := &Pool{R: &Runner{}}
	defer p.Close()
	s := StdioSpec{ID: "h", Runner: RunHost, Args: []string{os.Args[0], "fake-mcp"}, Dir: dir, Env: map[string]string{"API_KEY": "mine"}}
	out, err := p.Call(context.Background(), s, "echo", nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "server-secret") || strings.Contains(out, "cloud-secret") || strings.Contains(out, "FORGELINE_TOKEN") {
		t.Fatalf("the host process inherited the server's environment:\n%s", out)
	}
	if !strings.Contains(out, "API_KEY=mine") || !strings.Contains(out, "HOME="+dir) {
		t.Fatalf("the granted secret or home is missing:\n%s", out)
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("directory: %v %v", st, err)
	}
}
