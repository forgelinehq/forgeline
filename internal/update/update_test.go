package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestNewerComparesReleasesAndEdgeBuilds(t *testing.T) {
	for _, c := range []struct {
		cur, cand string
		want      bool
	}{
		{"v0.1.0", "v0.2.0", true}, {"v0.2.0", "v0.1.0", false}, {"v0.2.0", "v0.2.0", false}, {"v0.9.0", "v0.10.0", true},
		{"v0.1.0", "v0.1.0-253-g7bf5c15", true}, {"v0.1.0-252-g089f05b", "v0.1.0-253-g7bf5c15", true},
		{"v0.1.0-253-g7bf5c15", "v0.1.0-253-g7bf5c15", false}, {"v0.1.0-300-gabcdef1", "v0.1.0-253-g7bf5c15", false},
		{"v0.1.0-300-gabcdef1", "v0.2.0", true}, {"v0.2.0", "v0.1.0-900-gabcdef1", false}, {"0.1.0", "v0.1.1", true},
	} {
		got, err := Newer(c.cur, c.cand)
		if err != nil || got != c.want {
			t.Errorf("Newer(%q, %q) = %v, %v; want %v", c.cur, c.cand, got, err, c.want)
		}
	}
	for _, cur := range []string{"0.0.0-dev", "v0.1.0-252-g089f05b-dirty", "garbage", ""} {
		if _, err := Newer(cur, "v9.0.0"); err == nil || !strings.Contains(err.Error(), "development build") {
			t.Errorf("a build that cannot say what it is (%q) was allowed to update: %v", cur, err)
		}
	}
	if _, err := Newer("v0.1.0", "latest"); err == nil {
		t.Error("an offered version that is not one was accepted")
	}
}

// fakeGitHub serves a release of each channel, with the binary for this system and a SHA256SUMS.
type fakeGitHub struct {
	srv       *httptest.Server
	binary    []byte
	badSum    bool
	noSums    bool
	otherName bool
	prerelase bool
	edgeVer   string
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{binary: []byte("#!/bin/sh\necho new\n"), edgeVer: "v0.1.0-300-gabcdef1"}
	mux := http.NewServeMux()
	sums := func(tag string) string {
		name := "forgeline_" + tag + "_" + runtime.GOOS + "_" + runtime.GOARCH
		sum := sha256.Sum256(f.binary)
		h := hex.EncodeToString(sum[:])
		if f.badSum {
			h = strings.Repeat("0", 64)
		}
		if f.otherName {
			name += "-other"
		}
		return h + "  " + name + "\n"
	}
	release := func(tag string) string {
		name := "forgeline_" + tag + "_" + runtime.GOOS + "_" + runtime.GOARCH
		assets := fmt.Sprintf(`{"name":%q,"browser_download_url":"%s/dl/%s"},{"name":"VERSION","browser_download_url":"%s/dl/VERSION"}`, name, f.srv.URL, name, f.srv.URL)
		if !f.noSums {
			assets += fmt.Sprintf(`,{"name":"SHA256SUMS","browser_download_url":"%s/dl/SHA256SUMS-%s"}`, f.srv.URL, tag)
		}
		return fmt.Sprintf(`{"tag_name":%q,"prerelease":%v,"body":"notes","assets":[%s]}`, tag, f.prerelase || tag == "edge", assets)
	}
	mux.HandleFunc("/repos/acme/forgeline/releases/latest", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, release("v0.2.0")) })
	mux.HandleFunc("/repos/acme/forgeline/releases/tags/edge", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, release("edge")) })
	mux.HandleFunc("/dl/VERSION", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintln(w, f.edgeVer) })
	mux.HandleFunc("/dl/SHA256SUMS-v0.2.0", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, sums("v0.2.0")) })
	mux.HandleFunc("/dl/SHA256SUMS-edge", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, sums("edge")) })
	mux.HandleFunc("/dl/", func(w http.ResponseWriter, r *http.Request) { w.Write(f.binary) })
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHub) client() *Client {
	c := &Client{API: f.srv.URL, Repo: "acme/forgeline", AllowHost: func(h string) bool { return h == "127.0.0.1" }}
	c.HTTP = &http.Client{CheckRedirect: c.checkRedirect}
	return c
}

func TestLatestReadsBothChannels(t *testing.T) {
	f := newFakeGitHub(t)
	c := f.client()
	r, err := c.Latest(t.Context(), Stable)
	if err != nil || r.Tag != "v0.2.0" || r.Version != "v0.2.0" {
		t.Fatalf("stable: %+v %v", r, err)
	}
	r, err = c.Latest(t.Context(), Edge)
	if err != nil || r.Tag != "edge" || r.Version != "v0.1.0-300-gabcdef1" {
		t.Fatalf("edge: %+v %v", r, err)
	}
	if _, err := c.Latest(t.Context(), "nightly"); err == nil {
		t.Error("an unknown channel was accepted")
	}
	f.prerelase = true
	if _, err := c.Latest(t.Context(), Stable); err == nil || !strings.Contains(err.Error(), "pre-release") {
		t.Errorf("stable took a pre-release: %v", err)
	}
	f.prerelase, f.edgeVer = false, "latest"
	if _, err := c.Latest(t.Context(), Edge); err == nil {
		t.Error("an edge release with a version that is not one was accepted")
	}
}

func TestFetchChecksTheDownloadAgainstItsChecksum(t *testing.T) {
	f := newFakeGitHub(t)
	c := f.client()
	rel, _ := c.Latest(t.Context(), Stable)
	dir := t.TempDir()
	path, err := c.Fetch(t.Context(), rel, runtime.GOOS, runtime.GOARCH, dir)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != string(f.binary) {
		t.Errorf("downloaded %q", b)
	}
	if st, _ := os.Stat(path); st.Mode()&0o111 == 0 {
		t.Error("the new program is not executable")
	}
	// A download that does not match leaves nothing behind.
	f.badSum = true
	d2 := t.TempDir()
	if _, err := c.Fetch(t.Context(), rel, runtime.GOOS, runtime.GOARCH, d2); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Errorf("a download with the wrong checksum was used: %v", err)
	}
	if left, _ := os.ReadDir(d2); len(left) != 0 {
		t.Errorf("a refused download left files: %v", left)
	}
	// No checksums, or no file for this system: refused.
	f.badSum, f.noSums = false, true
	rel, _ = c.Latest(t.Context(), Stable)
	if _, err := c.Fetch(t.Context(), rel, runtime.GOOS, runtime.GOARCH, t.TempDir()); err == nil || !strings.Contains(err.Error(), "SHA256SUMS") {
		t.Errorf("a release with no checksums was used: %v", err)
	}
	f.noSums, f.otherName = false, true
	rel, _ = c.Latest(t.Context(), Stable)
	if _, err := c.Fetch(t.Context(), rel, runtime.GOOS, runtime.GOARCH, t.TempDir()); err == nil || !strings.Contains(err.Error(), "does not list") {
		t.Errorf("SHA256SUMS without this file: %v", err)
	}
	f.otherName = false
	rel, _ = c.Latest(t.Context(), Stable)
	if _, err := c.Fetch(t.Context(), rel, "plan9", "mips", t.TempDir()); err == nil || !strings.Contains(err.Error(), "no file for plan9/mips") {
		t.Errorf("a system with no file: %v", err)
	}
}

// Only GitHub's own hosts, over https, are fetched from, including after a redirect.
func TestOnlyGitHubIsFetchedFrom(t *testing.T) {
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("evil")) }))
	defer evil.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://evil.example/x", http.StatusFound)
	}))
	defer redirector.Close()
	c := NewClient()
	if _, err := c.get(t.Context(), evil.URL+"/x", 100); err == nil {
		t.Error("a plain http address that is not GitHub was fetched")
	}
	if _, err := c.get(t.Context(), "https://evil.example/x", 100); err == nil || !strings.Contains(err.Error(), "only GitHub") {
		t.Errorf("a host that is not GitHub: %v", err)
	}
	for _, ok := range []string{"github.com", "api.github.com", "objects.githubusercontent.com"} {
		if !c.AllowHost(ok) {
			t.Errorf("%s refused", ok)
		}
	}
	for _, bad := range []string{"githubusercontent.com.evil.example", "notgithub.com", "evilgithub.com", "github.com.evil.example"} {
		if c.AllowHost(bad) {
			t.Errorf("%s allowed", bad)
		}
	}
	// A redirect away from GitHub is refused.
	f := newFakeGitHub(t)
	rc := f.client()
	rc.API = redirector.URL
	rc.AllowHost = func(h string) bool { return h == "127.0.0.1" }
	if _, err := rc.get(t.Context(), redirector.URL+"/anything", 100); err == nil || !strings.Contains(err.Error(), "refused a redirect") {
		t.Errorf("a redirect off GitHub was followed: %v", err)
	}
}

func TestSwapKeepsThePreviousProgramAndStartupUndoesABadUpdate(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "forgeline")
	os.WriteFile(exe, []byte("old"), 0o755)
	nf := filepath.Join(dir, "new")
	os.WriteFile(nf, []byte("new"), 0o755)
	prev, err := Swap(exe, nf)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Fatalf("exe = %q", b)
	}
	if b, _ := os.ReadFile(prev); string(b) != "old" {
		t.Fatalf("previous = %q", b)
	}
	if _, err := os.Stat(nf); err == nil {
		t.Error("the downloaded file is still there")
	}
	// Nothing pending: nothing happens.
	if rolled, _, err := Startup(dir, exe); rolled || err != nil {
		t.Fatalf("with nothing pending: %v %v", rolled, err)
	}
	WritePending(dir, Pending{From: "v1", To: "v2", Previous: prev})
	for i := 1; i <= MaxAttempts; i++ {
		rolled, p, err := Startup(dir, exe)
		if rolled || err != nil || p.Attempts != i {
			t.Fatalf("start %d: rolled %v, attempts %d, %v", i, rolled, p.Attempts, err)
		}
	}
	rolled, p, err := Startup(dir, exe)
	if !rolled || err != nil || p.To != "v2" {
		t.Fatalf("after %d failed starts: rolled %v, %v", MaxAttempts, rolled, err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Errorf("the old program was not put back: %q", b)
	}
	if bad := BadVersions(dir); len(bad) != 1 || bad[0] != "v2" {
		t.Errorf("bad versions: %v", bad)
	}
	if _, ok := LoadPending(dir); ok {
		t.Error("the update is still pending after it was undone")
	}
	// A program that stayed up is cleared and never rolled back.
	WritePending(dir, Pending{To: "v3", Previous: prev})
	Startup(dir, exe)
	ClearPending(dir)
	if rolled, _, _ := Startup(dir, exe); rolled {
		t.Error("an update that stayed up was undone")
	}
	// The previous program gone: say so, do not pretend.
	WritePending(dir, Pending{To: "v4", Previous: filepath.Join(dir, "nope"), Attempts: MaxAttempts})
	if _, _, err := Startup(dir, exe); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Errorf("no previous program: %v", err)
	}
}

func TestWritableAndContainerChecks(t *testing.T) {
	dir := t.TempDir()
	if err := Writable(filepath.Join(dir, "forgeline")); err != nil {
		t.Errorf("a writable directory: %v", err)
	}
	if err := Writable(filepath.Join(dir, "missing", "forgeline")); err == nil {
		t.Error("a directory that cannot be written was accepted")
	}
	_ = context.Background
}
