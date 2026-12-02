package server

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/forgelinehq/forgeline/internal/authn"
	"github.com/forgelinehq/forgeline/internal/plugin"
)

// fakeToolRunner stands in for Docker: a build gives an image named after the source, a run answers what `out` says.
type fakeToolRunner struct {
	mu       sync.Mutex
	pingErr  error
	buildErr error
	hold     chan struct{} // when set, a build waits for it
	out      func(input string) (string, error)
	salt     string   // changes what a build of the same source gives
	builds   []string // the registries each build was allowed
	specs    []plugin.Spec
	removed  []string
}

func (f *fakeToolRunner) Ping(context.Context) error { return f.pingErr }

func (f *fakeToolRunner) Build(_ context.Context, _ string, src plugin.ToolSource, hosts []string) (plugin.BuildResult, error) {
	f.mu.Lock()
	f.builds = append(f.builds, strings.Join(hosts, " "))
	hold, err := f.hold, f.buildErr
	f.mu.Unlock()
	if hold != nil {
		<-hold
	}
	res := plugin.BuildResult{Base: src.Base + "@sha256:base", Log: "installed", Image: "sha256:" + sha(src.Files[0].Content)}
	if f.salt != "" {
		res.Image = "sha256:" + sha(src.Files[0].Content, f.salt)
	}
	if err != nil {
		res.Image = ""
	}
	return res, err
}

func (f *fakeToolRunner) RunTool(_ context.Context, s plugin.Spec, _ []string, input []byte) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.specs = append(f.specs, s)
	return f.out(string(input))
}

func (f *fakeToolRunner) RemoveImage(_ context.Context, image string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, image)
	return nil
}

func toolsHarness(t *testing.T) (*mcpHarness, *fakeToolRunner) {
	t.Helper()
	m := newMCPHarness(t)
	f := &fakeToolRunner{out: func(in string) (string, error) { return "echo " + in, nil }}
	m.srv.toolsRun = f
	m.admin.expect(200, "PUT", "/v1/ai/custom-tools/settings", map[string]any{"enabled": true})
	return m, f
}

func toolBody(name, code string) map[string]any {
	return map[string]any{"name": name, "description": "Echoes a word", "definition": map[string]any{
		"base": "python:3.14-slim", "files": []map[string]any{{"path": "main.py", "content": code}}, "run": []string{"python", "main.py"},
		"args":    []map[string]any{{"name": "word", "type": "string", "description": "What to say", "required": true}},
		"hosts":   []string{"api.example.com"},
		"secrets": []string{"TICKETS_TOKEN"},
		"tests":   []map[string]any{{"name": "says it", "args": map[string]any{"word": "hi"}, "contains": []string{"echo", `"hi"`}}},
	}}
}

func decodeTool(b []byte) (t CustomTool) { json.Unmarshal(b, &t); return t }

func (m *mcpHarness) checked(id string, n int) ToolCheck {
	m.t.Helper()
	var c ToolCheck
	m.waitFor("the tests to finish", func() bool {
		t := decodeTool(m.dev.expect(200, "GET", "/v1/ai/custom-tools/"+id, nil))
		if len(t.Versions) < n || t.Versions[n-1].Check == nil {
			return false
		}
		c = *t.Versions[n-1].Check
		return c.Status != toolBuilding
	})
	return c
}

// A developer saves a tool, has it built and tested with nothing a call would be granted, and sees how it went.
func TestAToolIsSavedBuiltAndTested(t *testing.T) {
	m, f := toolsHarness(t)
	tool := decodeTool(m.dev.expect(201, "POST", "/v1/ai/custom-tools", toolBody("Echo", "v1")))
	v := tool.Versions[0]
	if tool.ID != "echo" || v.N != 1 || v.By != "dev" || v.ByRole != "developer" || v.Check != nil || len(v.Hash) != 64 {
		t.Fatalf("saved: %+v", tool)
	}
	if len(f.builds) != 0 {
		t.Fatal("saving built something")
	}
	m.dev.expect(202, "POST", "/v1/ai/custom-tools/echo/versions/1/test", map[string]any{})
	c := m.checked("echo", 1)
	if c.Status != toolPassed || c.By != "dev" || !strings.HasPrefix(c.Image, "sha256:") || c.Base != "python:3.14-slim@sha256:base" || c.Log != "installed" || len(c.Results) != 1 || !c.Results[0].OK || !strings.Contains(c.Results[0].Output, `"word":"hi"`) {
		t.Fatalf("check: %+v", c)
	}
	if f.builds[0] != strings.Join(toolRegistries, " ") {
		t.Errorf("the build may reach %q", f.builds[0])
	}
	// The test ran as the built image with no hosts and no secrets, although the tool asks for both.
	if s := f.specs[0]; s.Image != c.Image || len(s.Hosts) != 0 || len(s.Env) != 0 || s.Network || s.ImageUser {
		t.Errorf("a test ran with %+v", s)
	}

	// Output without what a test expects fails it, and so does a tool that errors, and a build that does.
	for name, set := range map[string]func(){
		"does not contain": func() { f.out = func(string) (string, error) { return "echo nothing", nil } },
		"it broke":         func() { f.out = func(string) (string, error) { return "", errors.New("it broke") } },
		"no such package":  func() { f.buildErr = errors.New("no such package") },
	} {
		f.mu.Lock()
		f.buildErr = nil
		set()
		f.mu.Unlock()
		m.dev.expect(202, "POST", "/v1/ai/custom-tools/echo/versions/1/test", map[string]any{})
		c := m.checked("echo", 1)
		if b, _ := json.Marshal(c); c.Status != toolFailed || !strings.Contains(string(b), name) {
			t.Errorf("%s: %s", name, b)
		}
	}
	list := string(m.dev.expect(200, "GET", "/v1/ai/custom-tools", nil))
	if !strings.Contains(list, `"status":"failed"`) || !strings.Contains(list, `"enabled":true`) {
		t.Errorf("list: %s", list)
	}
	aud := string(m.admin.expect(200, "GET", "/v1/audit?limit=100", nil))
	for _, a := range []string{"ai.tool.settings", "ai.tool.create", "ai.tool.test"} {
		if !strings.Contains(aud, a) {
			t.Errorf("not in the audit log: %s", a)
		}
	}
}

// Versions never change; each has its own hash and check; images nobody names any more are removed.
func TestToolVersionsAndRemoval(t *testing.T) {
	m, f := toolsHarness(t)
	m.admin.createUser("dana", authn.Developer)
	dana := m.login("dana")
	m.dev.expect(201, "POST", "/v1/ai/custom-tools", toolBody("Echo", "v1"))
	m.dev.expect(409, "POST", "/v1/ai/custom-tools/echo/versions", toolBody("Echo", "v1"))
	m.dev.expect(202, "POST", "/v1/ai/custom-tools/echo/versions/1/test", map[string]any{})
	first := m.checked("echo", 1).Image
	two := decodeTool(dana.expect(201, "POST", "/v1/ai/custom-tools/echo/versions", toolBody("Echo", "v2")))
	if len(two.Versions) != 2 || two.Versions[1].By != "dana" || two.Versions[1].Hash == two.Versions[0].Hash || two.Versions[1].Check != nil || two.Versions[0].Check == nil || two.Versions[0].Def.Files[0].Content != "v1" {
		t.Fatalf("versions: %+v", two.Versions)
	}
	m.dev.expect(404, "POST", "/v1/ai/custom-tools/echo/versions/3/test", map[string]any{})
	dana.expect(202, "POST", "/v1/ai/custom-tools/echo/versions/2/test", map[string]any{})
	second := m.checked("echo", 2).Image
	if len(f.removed) != 0 {
		t.Errorf("removed %v although both versions are kept", f.removed)
	}
	// Rebuilding a version removes the image it replaced, unless another version is that image.
	m.dev.expect(201, "POST", "/v1/ai/custom-tools/echo/versions", toolBody("Echo", "v1")) // version 3: version 1 again
	m.dev.expect(202, "POST", "/v1/ai/custom-tools/echo/versions/3/test", map[string]any{})
	m.checked("echo", 3)
	f.mu.Lock()
	f.salt = "newer libraries"
	f.mu.Unlock()
	m.dev.expect(202, "POST", "/v1/ai/custom-tools/echo/versions/2/test", map[string]any{})
	newer := m.checked("echo", 2).Image
	m.waitFor("the replaced image to go", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.Equal(f.removed, []string{second})
	})

	dana.expect(403, "DELETE", "/v1/ai/custom-tools/echo", nil) // the creator's or an administrator's
	m.dev.expect(204, "DELETE", "/v1/ai/custom-tools/echo", nil)
	m.dev.expect(404, "GET", "/v1/ai/custom-tools/echo", nil)
	f.mu.Lock()
	defer f.mu.Unlock()
	slices.Sort(f.removed)
	f.removed = slices.Compact(f.removed)
	want := []string{first, second, newer}
	slices.Sort(want)
	if !slices.Equal(f.removed, want) {
		t.Errorf("removed %v, want %v", f.removed, want)
	}
}

func TestToolsAreOffUntilTurnedOnAndAnotherImageIsAnAdministrators(t *testing.T) {
	m := newMCPHarness(t)
	f := &fakeToolRunner{pingErr: errors.New("docker did not answer"), out: func(string) (string, error) { return `echo "hi"`, nil }}
	m.srv.toolsRun = f
	if out := string(m.dev.expect(409, "POST", "/v1/ai/custom-tools", toolBody("Echo", "v1"))); !strings.Contains(out, "tools are off") {
		t.Errorf("off: %s", out)
	}
	m.dev.expect(403, "PUT", "/v1/ai/custom-tools/settings", map[string]any{"enabled": true})
	m.admin.expect(409, "PUT", "/v1/ai/custom-tools/settings", map[string]any{"enabled": true})
	f.pingErr = nil
	m.admin.expect(400, "PUT", "/v1/ai/custom-tools/settings", map[string]any{"enabled": true, "registries": []string{"10.0.0.1"}})
	m.admin.expect(200, "PUT", "/v1/ai/custom-tools/settings", map[string]any{"enabled": true, "registries": []string{"pypi.org"}})
	v := newClientRole(t, m)
	v.expect(403, "GET", "/v1/ai/custom-tools", nil)

	body := toolBody("Other", "v1")
	body["definition"].(map[string]any)["base"] = "ghcr.io/someone/image:1"
	m.dev.expect(201, "POST", "/v1/ai/custom-tools", body)
	if out := string(m.dev.expect(403, "POST", "/v1/ai/custom-tools/other/versions/1/test", map[string]any{})); !strings.Contains(out, "an administrator builds") || len(f.builds) != 0 {
		t.Errorf("another image: %s", out)
	}
	m.admin.expect(202, "POST", "/v1/ai/custom-tools/other/versions/1/test", map[string]any{})
	m.checked("other", 1)
	if f.builds[0] != "pypi.org" {
		t.Errorf("the build may reach %q", f.builds[0])
	}
	// Off again: nothing new is saved or built.
	m.admin.expect(200, "PUT", "/v1/ai/custom-tools/settings", map[string]any{"enabled": false})
	m.admin.expect(409, "POST", "/v1/ai/custom-tools/other/versions/1/test", map[string]any{})
	m.admin.expect(409, "POST", "/v1/ai/custom-tools/other/versions", toolBody("Other", "v2"))
}

func newClientRole(t *testing.T, m *mcpHarness) *browser {
	t.Helper()
	m.admin.createUser("looker", authn.Viewer)
	return m.login("looker")
}

// One build at a time; one that nobody is running any more was interrupted; and one removed while building leaves
// no image behind.
func TestToolBuildsOneAtATime(t *testing.T) {
	m, f := toolsHarness(t)
	m.dev.expect(201, "POST", "/v1/ai/custom-tools", toolBody("One", "v1"))
	m.dev.expect(201, "POST", "/v1/ai/custom-tools", toolBody("Two", "v2"))
	hold := make(chan struct{})
	f.hold = hold
	m.dev.expect(202, "POST", "/v1/ai/custom-tools/one/versions/1/test", map[string]any{})
	if out := string(m.dev.expect(409, "POST", "/v1/ai/custom-tools/two/versions/1/test", map[string]any{})); !strings.Contains(out, "another tool is being built") {
		t.Errorf("a second build: %s", out)
	}
	if t1 := decodeTool(m.dev.expect(200, "GET", "/v1/ai/custom-tools/one", nil)); t1.Versions[0].Check.Status != toolBuilding {
		t.Errorf("while building: %+v", t1.Versions[0].Check)
	}
	m.dev.expect(204, "DELETE", "/v1/ai/custom-tools/one", nil)
	close(hold)
	m.waitFor("the removed tool's image to go", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return slices.Contains(f.removed, "sha256:"+sha("v1"))
	})
	m.dev.expect(404, "GET", "/v1/ai/custom-tools/one", nil)

	stored := decodeTool(m.dev.expect(200, "GET", "/v1/ai/custom-tools/two", nil))
	stored.Versions[0].Check = &ToolCheck{Status: toolBuilding}
	if err := m.srv.docs.Put(t.Context(), kindCustomTool, "two", stored); err != nil {
		t.Fatal(err)
	}
	if got := decodeTool(m.dev.expect(200, "GET", "/v1/ai/custom-tools/two", nil)).Versions[0].Check; got.Status != toolFailed || !strings.Contains(got.Error, "restart") {
		t.Errorf("after a restart: %+v", got)
	}
}

func TestToolDefinitionsAreChecked(t *testing.T) {
	m, _ := toolsHarness(t)
	def := func(change func(d map[string]any)) map[string]any {
		b := toolBody("Bad", "x")
		change(b["definition"].(map[string]any))
		return b
	}
	arg := func(name, typ, desc string) map[string]any {
		return map[string]any{"name": name, "type": typ, "description": desc}
	}
	test := func(args map[string]any, contains ...string) []map[string]any {
		return []map[string]any{{"name": "t", "args": args, "contains": contains}}
	}
	ok := map[string]any{"word": "hi"}
	// A message names what is wrong, so one check cannot stand in for another.
	bare := func(a map[string]any) func(map[string]any) {
		return func(d map[string]any) { d["args"], d["tests"] = []map[string]any{a}, test(map[string]any{}, "a") }
	}
	for want, change := range map[string]func(map[string]any){
		"args[0].name":                   bare(arg("Word", "string", "d")),
		"args[0].type":                   bare(arg("word", "object", "d")),
		"is not one of the tool's":       func(d map[string]any) { d["tests"] = test(map[string]any{"word": "a", "x": "b"}, "a") },
		"it takes a number":              func(d map[string]any) { d["args"] = []map[string]any{arg("word", "number", "d")} },
		"it takes a boolean":             func(d map[string]any) { d["args"] = []map[string]any{arg("word", "boolean", "d")} },
		"it takes a string":              func(d map[string]any) { d["tests"] = test(map[string]any{"word": true}, "a") },
		"tests[0].args.word: it takes a": func(d map[string]any) { d["tests"] = test(map[string]any{"word": []string{"a"}}, "a") },
	} {
		if resp, out := m.dev.do("POST", "/v1/ai/custom-tools", def(change)); resp.StatusCode != 400 || !strings.Contains(strings.ReplaceAll(string(out), `\u0027`, "'"), want) {
			t.Errorf("%s: %d %s", want, resp.StatusCode, out)
		}
	}
	for name, change := range map[string]func(map[string]any){
		"a bad source":        func(d map[string]any) { d["base"] = "" },
		"a bad argument name": func(d map[string]any) { d["args"] = []map[string]any{arg("Word", "string", "d")} },
		"an argument twice": func(d map[string]any) {
			d["args"] = []map[string]any{arg("word", "string", "d"), arg("word", "string", "d")}
		},
		"a bad type":             func(d map[string]any) { d["args"] = []map[string]any{arg("word", "object", "d")} },
		"no description":         func(d map[string]any) { d["args"] = []map[string]any{arg("word", "string", " ")} },
		"an address as a host":   func(d map[string]any) { d["hosts"] = []string{"127.0.0.1"} },
		"a bad secret":           func(d map[string]any) { d["secrets"] = []string{"token"} },
		"a secret twice":         func(d map[string]any) { d["secrets"] = []string{"A", "A"} },
		"no tests":               func(d map[string]any) { d["tests"] = []map[string]any{} },
		"a test expects nothing": func(d map[string]any) { d["tests"] = test(ok) },
		"an empty expectation":   func(d map[string]any) { d["tests"] = test(ok, "") },
		"an unknown argument":    func(d map[string]any) { d["tests"] = test(map[string]any{"word": "a", "x": 1}, "a") },
		"the wrong type":         func(d map[string]any) { d["tests"] = test(map[string]any{"word": 1}, "a") },
		"a required one missing": func(d map[string]any) { d["tests"] = test(map[string]any{}, "a") },
		"a long argument": func(d map[string]any) {
			d["tests"] = test(map[string]any{"word": strings.Repeat("x", maxPluginArgs)}, "a")
		},
		"an unknown field": func(d map[string]any) { d["privileged"] = true },
	} {
		if resp, out := m.dev.do("POST", "/v1/ai/custom-tools", def(change)); resp.StatusCode != 400 {
			t.Errorf("%s: %d %s", name, resp.StatusCode, out)
		}
	}
	noDesc := toolBody("Bad", "x")
	noDesc["description"] = " "
	m.dev.expect(400, "POST", "/v1/ai/custom-tools", noDesc)
}

// Writing tools is not yet the assistant's: its way into the console's API refuses the change.
func TestTheAssistantCannotWriteToolsYet(t *testing.T) {
	m, f := toolsHarness(t)
	m.turnOn()
	body, _ := json.Marshal(toolBody("Mine", "x"))
	evs := m.run(m.admin, map[string]any{"message": "make a tool", "autopilot": map[string]any{"minutes": 5, "steps": 5}},
		lookupReply("forgeline_api", map[string]any{"method": "POST", "path": "/v1/ai/custom-tools", "body": json.RawMessage(body)}), "Done.")
	if all, _ := json.Marshal(evs); !strings.Contains(string(all), "the assistant can change these parts of Forgeline") || len(f.builds) != 0 {
		t.Errorf("%s", all)
	}
	m.dev.expect(404, "GET", "/v1/ai/custom-tools/mine", nil)
}
