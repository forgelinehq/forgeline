package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgelinehq/forgeline/internal/authn"
)

// Guesses sent at the same moment must not all be checked: the attempt is counted before the password is.
func TestParallelGuessesCannotPassTheLimit(t *testing.T) {
	h := newConsoleHarness(t)
	h.adminBrowser("ada")

	const guesses = 40
	codes := make(chan int, guesses)
	var start, wg sync.WaitGroup
	start.Add(1)
	for range guesses {
		b := h.browser()
		wg.Add(1)
		go func() {
			defer wg.Done()
			start.Wait()
			resp, _ := b.do("POST", "/v1/auth/login", map[string]string{"username": "ada", "password": "wrong-wrong-wrong"})
			codes <- resp.StatusCode
		}()
	}
	start.Done()
	wg.Wait()
	close(codes)
	checked := 0
	for c := range codes {
		if c == http.StatusUnauthorized {
			checked++
		}
	}
	if checked > maxLoginFails {
		t.Fatalf("%d parallel guesses were checked, want at most %d", checked, maxLoginFails)
	}
}

func TestThrottleReservesAndReleases(t *testing.T) {
	var th throttle
	now := time.Now()
	for i := range maxLoginFails {
		if d, _ := th.begin(now, "k"); d != 0 {
			t.Fatalf("attempt %d refused", i)
		}
	}
	if d, note := th.begin(now, "k"); d == 0 || note {
		t.Fatalf("with every attempt in flight: wait %v note %v, want a wait and no note", d, note)
	}
	for range maxLoginFails {
		th.done(now, attemptAborted, "k")
	}
	if d, _ := th.begin(now, "k"); d != 0 {
		t.Fatal("attempts that were never checked still count")
	}
	th.done(now, attemptPassed, "k")
	if len(th.m) != 0 {
		t.Fatalf("a key with nothing against it is kept: %d entries", len(th.m))
	}
}

func TestThrottleForgetsIdleKeys(t *testing.T) {
	var th throttle
	then := time.Now()
	for i := range throttleSweepAt {
		k := strings.Repeat("x", 3) + string(rune('a'+i%26)) + time.Duration(i).String()
		th.begin(then, k)
		th.done(then, attemptFailed, k)
	}
	th.begin(then.Add(throttleForget+time.Minute), "new")
	if len(th.m) != 1 {
		t.Fatalf("%d entries after a sweep, want 1", len(th.m))
	}
}

// Anyone can call the sign-in endpoint, so what they send must not fill the audit log.
func TestAnonymousSignInsDoNotFillTheAuditLog(t *testing.T) {
	h := newConsoleHarness(t)
	admin := h.adminBrowser("ada")
	b := h.browser()

	long := strings.Repeat("a", 100_000)
	b.expect(401, "POST", "/v1/auth/login", map[string]string{"username": long, "password": "x"})
	for range maxLoginFails {
		b.expect(401, "POST", "/v1/auth/login", map[string]string{"username": "ada", "password": "wrong-wrong-wrong"})
	}
	for range 10 {
		b.expect(429, "POST", "/v1/auth/login", map[string]string{"username": "ada", "password": "wrong-wrong-wrong"})
	}

	var out struct{ Events []AuditEvent }
	body := admin.expect(200, "GET", "/v1/audit", nil)
	json.Unmarshal(body, &out)
	if strings.Contains(string(body), long[:1000]) {
		t.Error("an over-long username reached the audit log")
	}
	throttled := 0
	for _, e := range out.Events {
		if e.Action == "login.throttled" {
			throttled++
		}
	}
	if throttled != 1 {
		t.Errorf("%d login.throttled events for one lockout, want 1", throttled)
	}
}

func TestANewPasswordRevokesAPITokens(t *testing.T) {
	tests := []struct {
		name   string
		change func(admin, dev *browser)
	}{
		{"own change", func(_, dev *browser) {
			dev.expect(204, "POST", "/v1/me/password", map[string]string{"current": pw, "new": "a-brand-new-password"})
		}},
		{"administrator reset", func(admin, _ *browser) {
			admin.expect(200, "PATCH", "/v1/users/dev", map[string]any{"password": "a-brand-new-password"})
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newConsoleHarness(t)
			admin := h.adminBrowser("ada")
			admin.createUser("dev", authn.Developer)
			dev := h.login("dev")
			dev.expect(201, "POST", "/v1/tokens", map[string]any{"name": "laptop"})
			tc.change(admin, dev)
			var out struct{ Tokens []json.RawMessage }
			json.Unmarshal(admin.expect(200, "GET", "/v1/tokens?all=1", nil), &out)
			if len(out.Tokens) != 0 {
				t.Fatalf("%d tokens left after a new password", len(out.Tokens))
			}
		})
	}
}

func TestWorkDirectoriesArePrivate(t *testing.T) {
	h := newConsoleHarness(t)
	for _, d := range []string{"runs", "tmp"} {
		fi, err := os.Stat(filepath.Join(h.srv.cfg.DataDir, d))
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.Mode().Perm(); got != 0o700 {
			t.Errorf("%s is %o, want 700", d, got)
		}
	}
}
