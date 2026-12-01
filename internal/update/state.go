package update

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// A swap is written down before it happens, so that a start that follows a bad update can undo it.

// MaxAttempts is how many starts a new program gets to stay up before the old one is put back.
const MaxAttempts = 2

// StayUp is how long a new program must run before the update counts as good.
const StayUp = time.Minute

// Pending is an update that has been swapped in and not yet proved.
type Pending struct {
	From     string    `json:"from"`
	To       string    `json:"to"`
	Previous string    `json:"previous"` // the old program, kept beside the new one
	At       time.Time `json:"at"`
	Attempts int       `json:"attempts"` // starts since the swap
}

func pendingFile(dir string) string { return filepath.Join(dir, "update-pending.json") }
func badFile(dir string) string     { return filepath.Join(dir, "update-bad.json") }

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// WritePending records an update about to take effect.
func WritePending(dir string, p Pending) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return writeJSON(pendingFile(dir), p)
}

// LoadPending reads an update that has not been proved.
func LoadPending(dir string) (Pending, bool) {
	var p Pending
	b, err := os.ReadFile(pendingFile(dir))
	if err != nil || json.Unmarshal(b, &p) != nil || p.To == "" {
		return Pending{}, false
	}
	return p, true
}

// ClearPending says the update stayed up.
func ClearPending(dir string) { os.Remove(pendingFile(dir)) }

// MarkBad remembers a version that could not stay up, so it is never tried again.
func MarkBad(dir, version string) error {
	bad := BadVersions(dir)
	if !slices.Contains(bad, version) {
		bad = append(bad, version)
	}
	return writeJSON(badFile(dir), bad)
}

// BadVersions are the versions that could not stay up.
func BadVersions(dir string) []string {
	var bad []string
	if b, err := os.ReadFile(badFile(dir)); err == nil {
		_ = json.Unmarshal(b, &bad)
	}
	return bad
}

// Startup is called when the server starts. After a swap it counts the start; when the new program has already failed
// MaxAttempts times it puts the previous one back at exe, marks the new version bad and says so: the caller then runs exe
// again.
func Startup(dir, exe string) (rolledBack bool, p Pending, err error) {
	p, ok := LoadPending(dir)
	if !ok {
		return false, Pending{}, nil
	}
	p.Attempts++
	if p.Attempts <= MaxAttempts {
		return false, p, WritePending(dir, p)
	}
	if _, err := os.Stat(p.Previous); err != nil {
		ClearPending(dir)
		return false, p, fmt.Errorf("version %s keeps failing and the previous program %s is gone", p.To, p.Previous)
	}
	if err := os.Rename(p.Previous, exe); err != nil {
		return false, p, fmt.Errorf("putting the previous program back: %w", err)
	}
	_ = MarkBad(dir, p.To)
	ClearPending(dir)
	return true, p, nil
}
