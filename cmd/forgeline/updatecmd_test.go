package main

import (
	"bytes"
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

	"github.com/forgelinehq/forgeline/internal/update"
	"github.com/forgelinehq/forgeline/internal/version"
)

func fakeStable(t *testing.T, tag string, binary []byte) *update.Client {
	var srv *httptest.Server
	mux := http.NewServeMux()
	name := "forgeline_" + tag + "_" + runtime.GOOS + "_" + runtime.GOARCH
	mux.HandleFunc("/repos/acme/forgeline/releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"tag_name":%q,"assets":[{"name":%q,"browser_download_url":"%s/dl/f"},{"name":"SHA256SUMS","browser_download_url":"%s/dl/s"}]}`, tag, name, srv.URL, srv.URL)
	})
	mux.HandleFunc("/dl/s", func(w http.ResponseWriter, _ *http.Request) {
		sum := sha256.Sum256(binary)
		fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), name)
	})
	mux.HandleFunc("/dl/f", func(w http.ResponseWriter, _ *http.Request) { w.Write(binary) })
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &update.Client{API: srv.URL, Repo: "acme/forgeline", AllowHost: func(h string) bool { return h == "127.0.0.1" }, HTTP: &http.Client{}}
}

func TestUpdateCommandChecksAndSwapsTheProgram(t *testing.T) {
	old := version.Version
	defer func() { version.Version = old }()
	exe := filepath.Join(t.TempDir(), "forgeline")
	os.WriteFile(exe, []byte("old"), 0o755)
	client := fakeStable(t, "v0.2.0", []byte("new program"))

	version.Version = "0.0.0-dev"
	var out, errb bytes.Buffer
	if code := runUpdate(t.Context(), nil, &out, &errb, client, exe); code != 1 || !strings.Contains(errb.String(), "development build") {
		t.Fatalf("a development build: %d %s", code, errb.String())
	}
	version.Version = "v0.1.0"
	out.Reset()
	errb.Reset()
	if code := runUpdate(t.Context(), []string{"--check"}, &out, &errb, client, exe); code != 0 || !strings.Contains(out.String(), "v0.2.0 is available") {
		t.Fatalf("check: %d %s %s", code, out.String(), errb.String())
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatal("--check changed the program")
	}
	out.Reset()
	if code := runUpdate(t.Context(), nil, &out, &errb, client, exe); code != 0 || !strings.Contains(out.String(), "updated") {
		t.Fatalf("update: %d %s %s", code, out.String(), errb.String())
	}
	if b, _ := os.ReadFile(exe); string(b) != "new program" {
		t.Errorf("program: %q", b)
	}
	if b, _ := os.ReadFile(exe + ".previous"); string(b) != "old" {
		t.Errorf("previous: %q", b)
	}
	// Already newest.
	version.Version = "v0.2.0"
	out.Reset()
	if code := runUpdate(t.Context(), nil, &out, &errb, client, exe); code != 0 || !strings.Contains(out.String(), "is the newest") {
		t.Errorf("newest: %d %s", code, out.String())
	}
	if code := runUpdate(t.Context(), []string{"--channel", "nightly"}, &out, &errb, client, exe); code != 2 {
		t.Errorf("a bad channel: %d", code)
	}
}
