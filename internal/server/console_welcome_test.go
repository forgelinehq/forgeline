package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The welcome panel says what runs without asking, so it must follow Full control, autopilot and plan mode.
const consoleWelcomeCheck = `
import { welcome } from './welcome.mjs';
let failed = false;
const check = (name, state, has, hasNot) => {
  const said = JSON.stringify(welcome({ label: 'Chat', ...state }));
  for (const w of has) if (!said.includes(w)) { failed = true; console.log(name + ': missing ' + w + ' in ' + said); }
  for (const w of hasNot) if (said.includes(w)) { failed = true; console.log(name + ': still says ' + w); }
};
check('asking', {}, ['never see secret values', 'until you press Confirm', 'wait for your yes'], ['without asking', 'Allow all']);
check('autopilot', { autopilot: true }, ['never see secret values', 'without asking', 'proposal'], ['press Confirm', 'wait for your yes']);
check('full control', { full: true, autopilot: true }, ['read secrets', 'protected ones too', 'asks you once', 'permission rules'], ['never see secret', 'press Confirm', 'wait for your yes', 'proposal']);
check('plan', { plan: true }, ['change nothing'], ['press Confirm', 'without asking']);
check('plan with full control', { plan: true, full: true }, ['change nothing', 'read secrets'], ['without asking', 'never see secret']);
if (failed) process.exit(1);
`

func TestConsoleWelcomeText(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	src, err := uiFiles.ReadFile("ui/lib/welcome.js")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, body := range map[string][]byte{"welcome.mjs": src, "check.mjs": []byte(consoleWelcomeCheck)} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command(node, filepath.Join(dir, "check.mjs")).CombinedOutput(); err != nil {
		t.Errorf("%s", out)
	}
	page, _ := uiFiles.ReadFile("ui/lib/assistant.js")
	for _, want := range []string{"full: !!allowAll?.yours", "autopilot: apOn", "redrawWelcome();"} {
		if !strings.Contains(string(page), want) {
			t.Errorf("the panel lost %q", want)
		}
	}
}
