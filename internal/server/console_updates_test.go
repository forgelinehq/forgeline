package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgelinehq/forgeline/internal/update"
)

// fakeReleases serves the stable and edge releases of a project, with the file for this system.
type fakeReleases struct {
	mu     sync.Mutex
	srv    *httptest.Server
	binary []byte
	badSum bool
	stable string
	edge   string
}

func newFakeReleases(t *testing.T) *fakeReleases {
	f := &fakeReleases{binary: []byte("#!/bin/sh\necho new program\n"), stable: "v0.2.0", edge: "v0.1.0-300-gabcdef1"}
	mux := http.NewServeMux()
	release := func(tag, ver string) string {
		name := "forgeline_" + tag + "_" + runtime.GOOS + "_" + runtime.GOARCH
		return fmt.Sprintf(`{"tag_name":%q,"prerelease":%v,"assets":[{"name":%q,"browser_download_url":"%s/dl/%s"},{"name":"VERSION","browser_download_url":"%s/dl/VERSION"},{"name":"SHA256SUMS","browser_download_url":"%s/dl/SUMS-%s"}]}`,
			tag, tag == "edge", name, f.srv.URL, name, f.srv.URL, f.srv.URL, tag)
	}
	mux.HandleFunc("/repos/acme/forgeline/releases/latest", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, release(f.get().stable, "")) })
	mux.HandleFunc("/repos/acme/forgeline/releases/tags/edge", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, release("edge", "")) })
	mux.HandleFunc("/dl/VERSION", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, f.get().edge) })
	sums := func(tag string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			g := f.get()
			sum := sha256.Sum256(g.binary)
			h := hex.EncodeToString(sum[:])
			if g.badSum {
				h = strings.Repeat("0", 64)
			}
			fmt.Fprintf(w, "%s  forgeline_%s_%s_%s\n", h, tag, runtime.GOOS, runtime.GOARCH)
		}
	}
	mux.HandleFunc("/dl/SUMS-edge", sums("edge"))
	mux.HandleFunc("/dl/SUMS-v0.2.0", sums("v0.2.0"))
	mux.HandleFunc("/dl/SUMS-v0.3.0", sums("v0.3.0"))
	mux.HandleFunc("/dl/", func(w http.ResponseWriter, _ *http.Request) { w.Write(f.get().binary) })
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

// get is a snapshot, so a test can change what is served while a request is in flight.
func (f *fakeReleases) get() fakeReleases {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fakeReleases{binary: f.binary, badSum: f.badSum, stable: f.stable, edge: f.edge}
}

func (f *fakeReleases) set(fn func(*fakeReleases)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

// updateHarness is a server that thinks it is v0.1.0-100-gaaaaaaa, whose program is a file in a temporary directory.
func updateHarness(t *testing.T) (*mcpHarness, *fakeReleases, string) {
	t.Helper()
	m := newMCPHarness(t)
	f := newFakeReleases(t)
	exe := filepath.Join(t.TempDir(), "forgeline")
	if err := os.WriteFile(exe, []byte("old program"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &update.Client{API: f.srv.URL, Repo: "acme/forgeline", AllowHost: func(h string) bool { return h == "127.0.0.1" }, HTTP: &http.Client{}}
	m.srv.updateClient, m.srv.updateExe, m.srv.versionOverride = c, exe, "v0.1.0-100-gaaaaaaa"
	return m, f, exe
}

func updatesView(t *testing.T, b *browser) UpdateViewJSON {
	t.Helper()
	var v UpdateViewJSON
	if err := json.Unmarshal(b.expect(200, "GET", "/v1/settings/updates", nil), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestUpdatesAreOffUntilAnAdministratorChoosesAChannel(t *testing.T) {
	m, _, _ := updateHarness(t)
	m.dev.expect(403, "GET", "/v1/settings/updates", nil)
	m.dev.expect(403, "PUT", "/v1/settings/updates", map[string]any{"channel": "edge"})
	m.dev.expect(403, "POST", "/v1/settings/updates/check", nil)
	m.dev.expect(403, "POST", "/v1/settings/updates/apply", map[string]any{})
	v := updatesView(t, m.admin)
	if v.Channel != update.Off || v.Auto || !v.Supported || v.Current != "v0.1.0-100-gaaaaaaa" || v.Available {
		t.Fatalf("the default: %+v", v)
	}
	m.admin.expect(400, "POST", "/v1/settings/updates/check", nil)                           // no channel yet
	m.admin.expect(400, "POST", "/v1/settings/updates/apply", map[string]any{})              // nor can it apply
	m.admin.expect(400, "PUT", "/v1/settings/updates", map[string]any{"channel": "nightly"}) // not a channel
	v = func() UpdateViewJSON {
		var x UpdateViewJSON
		json.Unmarshal(m.admin.expect(200, "PUT", "/v1/settings/updates", map[string]any{"channel": "stable", "auto": true}), &x)
		return x
	}()
	if v.Channel != update.Stable || !v.Auto {
		t.Fatalf("saved: %+v", v)
	}
	// Off clears the automatic choice.
	json.Unmarshal(m.admin.expect(200, "PUT", "/v1/settings/updates", map[string]any{"channel": "off", "auto": true}), &v)
	if v.Channel != update.Off || v.Auto {
		t.Errorf("off keeps automatic on: %+v", v)
	}
	if aud := string(m.admin.expect(200, "GET", "/v1/audit?action=settings.updates", nil)); !strings.Contains(aud, "channel stable, automatic: true") {
		t.Errorf("the setting is not audited: %s", aud)
	}
}

func TestADevelopmentBuildOrAContainerCannotUpdateItself(t *testing.T) {
	m, _, _ := updateHarness(t)
	m.srv.versionOverride = "0.0.0-dev"
	v := updatesView(t, m.admin)
	if v.Supported || !strings.Contains(v.Why, "development build") {
		t.Fatalf("a development build: %+v", v)
	}
	m.admin.expect(400, "PUT", "/v1/settings/updates", map[string]any{"channel": "edge", "auto": true})
	m.srv.versionOverride = "v0.1.0-100-gaaaaaaa"
	m.srv.updateExe = filepath.Join(t.TempDir(), "no", "such", "dir", "forgeline")
	if v := updatesView(t, m.admin); v.Supported || !strings.Contains(v.Why, "not writable") {
		t.Errorf("a directory that cannot be written: %+v", v)
	}
}

func TestCheckingFindsANewerReleaseAndApplyingSwapsItInAndRestarts(t *testing.T) {
	m, f, exe := updateHarness(t)
	m.admin.expect(200, "PUT", "/v1/settings/updates", map[string]any{"channel": "stable"})
	var v UpdateViewJSON
	json.Unmarshal(m.admin.expect(200, "POST", "/v1/settings/updates/check", nil), &v)
	if v.LatestVersion != "v0.2.0" || !v.Available || v.LastCheck.IsZero() {
		t.Fatalf("after a check: %+v", v)
	}
	// Something running: refused unless forced.
	feed, _ := m.srv.feeds.start("ada", "c1", "working", func() {})
	body := string(m.admin.expect(409, "POST", "/v1/settings/updates/apply", map[string]any{}))
	if !strings.Contains(body, "1 run(s) are working") {
		t.Errorf("busy: %s", body)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old program" {
		t.Fatal("a refused update changed the program")
	}
	feed.finish()
	// A download that fails its checksum changes nothing.
	f.set(func(g *fakeReleases) { g.badSum = true })
	m.admin.expect(400, "POST", "/v1/settings/updates/apply", map[string]any{})
	if b, _ := os.ReadFile(exe); string(b) != "old program" {
		t.Fatal("a download that failed its checksum was swapped in")
	}
	if _, ok := update.LoadPending(m.srv.cfg.DataDir); ok {
		t.Error("a refused update left a pending record")
	}
	f.set(func(g *fakeReleases) { g.badSum = false })
	// Applied: the program is replaced, the old one is kept, the swap is recorded, and a restart is asked for.
	select {
	case <-m.srv.RestartRequested():
		t.Fatal("a restart was asked for before anything was applied")
	default:
	}
	var out struct {
		From, To   string
		Restarting bool
	}
	json.Unmarshal(m.admin.expect(202, "POST", "/v1/settings/updates/apply", map[string]any{}), &out)
	if out.From != "v0.1.0-100-gaaaaaaa" || out.To != "v0.2.0" || !out.Restarting {
		t.Fatalf("applied: %+v", out)
	}
	if b, _ := os.ReadFile(exe); string(b) != string(f.get().binary) {
		t.Errorf("the program is %q", b)
	}
	if b, _ := os.ReadFile(exe + ".previous"); string(b) != "old program" {
		t.Errorf("the previous program: %q", b)
	}
	if p, ok := update.LoadPending(m.srv.cfg.DataDir); !ok || p.To != "v0.2.0" || p.Previous != exe+".previous" || p.Attempts != 0 {
		t.Errorf("pending: %+v %v", p, ok)
	}
	select {
	case <-m.srv.RestartRequested():
	case <-time.After(time.Second):
		t.Error("no restart was asked for")
	}
	v = updatesView(t, m.admin)
	if !v.RestartPending || v.Applied == nil || v.Applied.To != "v0.2.0" || v.Applied.By != "ada" {
		t.Errorf("after applying: %+v", v)
	}
	m.admin.expect(400, "POST", "/v1/settings/updates/apply", map[string]any{}) // only once
	if aud := string(m.admin.expect(200, "GET", "/v1/audit?action=update.apply", nil)); !strings.Contains(aud, "v0.1.0-100-gaaaaaaa to v0.2.0") {
		t.Errorf("the update is not audited: %s", aud)
	}
}

func TestOnlyANewerVersionThatHasNotFailedBeforeIsApplied(t *testing.T) {
	m, f, exe := updateHarness(t)
	m.admin.expect(200, "PUT", "/v1/settings/updates", map[string]any{"channel": "edge"})
	// Edge offers an older build than this server: nothing to do.
	f.set(func(g *fakeReleases) { g.edge = "v0.1.0-50-g1111111" })
	m.admin.expect(200, "POST", "/v1/settings/updates/check", nil)
	if v := updatesView(t, m.admin); v.Available {
		t.Errorf("an older version is offered: %+v", v)
	}
	m.admin.expect(400, "POST", "/v1/settings/updates/apply", map[string]any{})
	// The same version: nothing to do.
	f.set(func(g *fakeReleases) { g.edge = "v0.1.0-100-gaaaaaaa" })
	m.admin.expect(400, "POST", "/v1/settings/updates/apply", map[string]any{})
	// A newer one that was tried before and could not stay up is not tried again.
	f.set(func(g *fakeReleases) { g.edge = "v0.1.0-300-gabcdef1" })
	update.MarkBad(m.srv.cfg.DataDir, "v0.1.0-300-gabcdef1")
	m.admin.expect(200, "POST", "/v1/settings/updates/check", nil)
	if v := updatesView(t, m.admin); v.Available || len(v.BadVersions) != 1 {
		t.Errorf("a bad version is offered: %+v", v)
	}
	if body := string(m.admin.expect(400, "POST", "/v1/settings/updates/apply", map[string]any{})); !strings.Contains(body, "could not stay up") {
		t.Errorf("bad version: %s", body)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old program" {
		t.Error("the program changed")
	}
}

// By itself: only when chosen, only for a newer version, and only when nothing is running.
func TestAutomaticUpdatesWaitForTheServerToBeIdle(t *testing.T) {
	m, _, exe := updateHarness(t)
	ctx := t.Context()
	m.admin.expect(200, "PUT", "/v1/settings/updates", map[string]any{"channel": "stable", "auto": false})
	m.srv.updaterTick(ctx)
	if b, _ := os.ReadFile(exe); string(b) != "old program" {
		t.Fatal("it updated by itself though that was not chosen")
	}
	if v := updatesView(t, m.admin); v.LatestVersion != "v0.2.0" {
		t.Errorf("it did not even look: %+v", v)
	}
	m.admin.expect(200, "PUT", "/v1/settings/updates", map[string]any{"channel": "stable", "auto": true})
	feed, _ := m.srv.feeds.start("ada", "c1", "working", func() {})
	m.srv.updaterTick(ctx)
	if b, _ := os.ReadFile(exe); string(b) != "old program" {
		t.Fatal("it updated while a run was working")
	}
	feed.finish()
	m.srv.updaterTick(ctx)
	if b, _ := os.ReadFile(exe); strings.Contains(string(b), "old program") {
		t.Fatal("it did not update when idle")
	}
	select {
	case <-m.srv.RestartRequested():
	default:
		t.Error("no restart was asked for")
	}
	if aud := string(m.admin.expect(200, "GET", "/v1/audit?action=update.apply", nil)); !strings.Contains(aud, "by itself") {
		t.Errorf("the automatic update is not audited: %s", aud)
	}
}
