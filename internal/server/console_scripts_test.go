package server

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A script with a syntax error leaves the whole console blank, and no other test loads every one.
func TestConsoleScriptsParse(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	n := 0
	err = fs.WalkDir(uiFiles, "ui", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".js") || strings.Contains(path, "vendor") {
			return err
		}
		src, err := uiFiles.ReadFile(path)
		if err != nil {
			return err
		}
		n++
		tmp := filepath.Join(dir, "module.mjs") // the console's scripts are ES modules
		if err := os.WriteFile(tmp, src, 0o600); err != nil {
			return err
		}
		if out, err := exec.Command(node, "--check", tmp).CombinedOutput(); err != nil {
			t.Errorf("%s: %s", path, out)
		}
		return nil
	})
	if err != nil || n < 20 {
		t.Fatalf("checked %d scripts: %v", n, err)
	}
}
