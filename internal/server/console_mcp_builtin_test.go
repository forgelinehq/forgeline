package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeJenkins answers the few URLs the built-in tools use, as an old Jenkins would, and records what it was asked.
type fakeJenkins struct {
	mu    sync.Mutex
	paths []string
	auths map[string]bool
	log   string
}

func (f *fakeJenkins) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.paths = append(f.paths, r.URL.RequestURI())
	if f.auths == nil {
		f.auths = map[string]bool{}
	}
	f.auths[r.Header.Get("Authorization")] = true
	f.mu.Unlock()
	if r.Header.Get("Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("alice:tok-123")) {
		http.Error(w, "no", http.StatusUnauthorized)
		return
	}
	w.Header().Set("X-Jenkins", "2.346.3")
	p := r.URL.Path
	switch {
	case strings.HasSuffix(p, "/logText/progressiveText"):
		size := len(f.log)
		start, _ := strconv.Atoi(r.URL.Query().Get("start"))
		if start > size {
			start = size
		}
		w.Header().Set("X-Text-Size", strconv.Itoa(size))
		fmt.Fprint(w, f.log[start:])
	case p == "/api/json":
		fmt.Fprint(w, `{"mode":"NORMAL","numExecutors":2,"quietingDown":false}`)
	case p == "/queue/api/json":
		fmt.Fprint(w, `{"items":[{"id":7,"why":"Waiting for next available executor","task":{"name":"deploy"}}]}`)
	case strings.Contains(p, "/missing"):
		http.NotFound(w, r)
	case strings.HasSuffix(p, "/api/json") && !strings.Contains(p, "/job/"):
		fmt.Fprint(w, `{}`)
	default:
		fmt.Fprint(w, `{"jobs":[{"name":"build","color":"blue","fullName":"team/build"}],"name":"build","number":42,"result":"FAILURE"}`)
	}
}

func TestBuiltinJenkinsConnector(t *testing.T) {
	m := newMCPHarness(t)
	fj := &fakeJenkins{}
	jen := httptest.NewServer(fj)
	defer jen.Close()
	m.admin.expect(201, "PUT", "/v1/secrets/JENKINS_LOGIN", map[string]any{"value": "alice:tok-123"})
	m.admin.expect(201, "PUT", "/v1/secrets/JENKINS_BAD", map[string]any{"value": "not-a-pair"})
	body := func(over map[string]any) map[string]any {
		b := map[string]any{"id": "jenkins", "name": "Jenkins", "kind": "builtin", "builtin": "jenkins", "url": jen.URL, "auth_secret": "JENKINS_LOGIN"}
		for k, v := range over {
			b[k] = v
		}
		return b
	}
	// What a request may not be.
	for name, over := range map[string]map[string]any{
		"unknown service":         {"builtin": "nope"},
		"no secret":               {"auth_secret": ""},
		"secret not in the vault": {"auth_secret": "ABSENT"},
		"plain http, not private": {"url": "http://jenkins.example.com:8080"},
		"an image":                {"image": "x"},
		"oauth":                   {"oauth": true},
	} {
		if msg := string(m.admin.expect(400, "POST", "/v1/mcp-servers", body(over))); msg == "" {
			t.Errorf("%s: accepted", name)
		}
	}
	m.dev.expect(403, "POST", "/v1/mcp-servers", body(nil))
	m.admin.expect(201, "POST", "/v1/mcp-servers", body(nil))
	var got MCPServer
	json.Unmarshal(m.admin.expect(200, "POST", "/v1/mcp-servers/jenkins/discover", nil), &got)
	if len(got.Tools) != 6 {
		t.Fatalf("tools: %+v", got.Tools)
	}
	for _, tl := range got.Tools {
		if !tl.ReadOnly || tl.Writes || tl.Enabled {
			t.Errorf("%s: read_only=%v writes=%v enabled=%v; a built-in tool only reads and starts off", tl.Name, tl.ReadOnly, tl.Writes, tl.Enabled)
		}
	}
	if raw := string(m.admin.expect(200, "GET", "/v1/mcp-servers", nil)); strings.Contains(raw, "tok-123") || strings.Contains(raw, base64.StdEncoding.EncodeToString([]byte("alice:tok-123"))) {
		t.Fatal("the Jenkins credentials are shown")
	}

	// Calls, through the same dial the assistant and agents use.
	var srv MCPServer
	if err := m.harness.srv.docs.Get(context.Background(), kindMCPServer, "jenkins", &srv); err != nil {
		t.Fatal(err)
	}
	sess, err := mcpDial(context.Background(), m.harness.srv, srv)
	if err != nil {
		t.Fatal(err)
	}
	call := func(tool string, args map[string]any) (string, error) {
		return sess.Call(context.Background(), tool, args)
	}
	if out, err := call("status", nil); err != nil || !strings.Contains(out, "2.346.3") || !strings.Contains(out, "NORMAL") {
		t.Errorf("status: %q %v", out, err)
	}
	if out, err := call("list_jobs", map[string]any{"folder": "team/sub dir"}); err != nil || !strings.Contains(out, "team/build") {
		t.Errorf("list_jobs: %q %v", out, err)
	}
	if out, err := call("get_build", map[string]any{"job": "team/build", "build": float64(42)}); err != nil || !strings.Contains(out, "FAILURE") {
		t.Errorf("get_build: %q %v", out, err)
	}
	if out, err := call("queue", nil); err != nil || !strings.Contains(out, "Waiting for next available executor") {
		t.Errorf("queue: %q %v", out, err)
	}
	// A log of a million lines is read from its end only.
	var lg strings.Builder
	for i := 1; i <= 100000; i++ {
		fmt.Fprintf(&lg, "line %d\n", i)
	}
	fj.mu.Lock()
	fj.log = lg.String()
	fj.mu.Unlock()
	out, err := call("build_log", map[string]any{"job": "team/build", "build": "lastFailedBuild", "lines": float64(3)})
	if err != nil || !strings.HasSuffix(out, "line 99998\nline 99999\nline 100000") || strings.Contains(out, "line 1\n") {
		t.Errorf("build_log: %q %v", out, err)
	}
	// Nothing the caller sends can leave the job path or reach another address.
	for name, args := range map[string]map[string]any{
		"dot dot":         {"job": "../../script", "build": "1"},
		"encoded slash":   {"job": "a%2f..%2fb", "build": "1"},
		"query":           {"job": "a?x=1", "build": "1"},
		"backslash":       {"job": `a\b`, "build": "1"},
		"empty":           {"job": "", "build": "1"},
		"word for build":  {"job": "a", "build": "../x"},
		"build with path": {"job": "a", "build": "1/consoleFull"},
		"too many lines":  {"job": "a", "build": "1", "lines": float64(99999)},
	} {
		tool := "get_build"
		if name == "too many lines" {
			tool = "build_log"
		}
		if out, err := call(tool, args); err == nil {
			t.Errorf("%s: accepted: %q", name, out)
		}
	}
	fj.mu.Lock()
	for _, p := range fj.paths {
		if strings.Contains(p, "..") || strings.Contains(p, "/script") || strings.Contains(p, "consoleFull") {
			t.Errorf("a refused call reached Jenkins: %s", p)
		}
	}
	fj.mu.Unlock()
	if _, err := call("get_job", map[string]any{"job": "missing"}); err == nil || !strings.Contains(err.Error(), "no such job") {
		t.Errorf("a missing job: %v", err)
	}

	// Wrong credentials say so, and a secret that is not user:token is explained.
	m.admin.expect(201, "PUT", "/v1/secrets/JENKINS_WRONG", map[string]any{"value": "alice:other"})
	wrong := srv
	wrong.AuthSecret = "JENKINS_WRONG"
	if s2, err := mcpDial(context.Background(), m.harness.srv, wrong); err != nil {
		t.Fatal(err)
	} else if _, err := s2.Call(context.Background(), "status", nil); err == nil || !strings.Contains(err.Error(), "refused the credentials") {
		t.Errorf("wrong token: %v", err)
	}
	bad := srv
	bad.AuthSecret = "JENKINS_BAD"
	if _, err := mcpDial(context.Background(), m.harness.srv, bad); err == nil || !strings.Contains(err.Error(), "user:api-token") {
		t.Errorf("a secret that is not user:token: %v", err)
	}
}
