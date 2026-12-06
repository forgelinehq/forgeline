package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The Settings menu (ui/lib/settingsnav.js) is plain data and functions, so it runs under Node.
// Skipped where Node is not installed.
const settingsNavCases = `
import { SETTINGS, visibleGroups, isSettingsPath, activeItem, activeGroup, matchesSearch, settingState, canOpenSettings } from './settingsnav.mjs';

let failed = 0;
const eq = (name, got, want) => {
  const g = JSON.stringify(got), w = JSON.stringify(want);
  if (g !== w) { failed++; console.error('FAIL ' + name + '\n  got  ' + g + '\n  want ' + w); }
};
const links = (role) => visibleGroups(role).flatMap(g => g.items.filter(i => !i.planned).map(i => i.path));

// Who sees what.
eq('an administrator sees every page', links('admin'), ['/setup', '/people', '/sso', '/updates', '/integrations', '/secrets', '/connectors', '/mcp-servers', '/registries', '/opentelemetry', '/alarm-intake', '/image-builds', '/providers', '/integrations/claude/settings', '/assistant-permissions', '/step-capabilities', '/memory', '/account']);
eq('a developer does not see People, registries or image builds', links('developer'), ['/setup', '/integrations', '/secrets', '/providers', '/integrations/claude/settings', '/assistant-permissions', '/memory', '/account']);
eq('a viewer sees only their own tokens', links('viewer'), ['/account']);
eq('an unknown role sees nothing', links('nobody'), []);
eq('a group with no pages for the role is left out', visibleGroups('developer').map(g => g.title), ['Workspace', 'Connections', 'AI', 'Developer']);
eq('every entry has an icon', SETTINGS.every(g => g.items.every(i => i.icon)), true);
eq('settings open for developers and administrators only', [canOpenSettings('viewer'), canOpenSettings('developer'), canOpenSettings('admin')], [false, true, true]);

// Planned entries are shown but are never links.
const planned = SETTINGS.flatMap(g => g.items).filter(i => i.planned);
eq('planned entries have no path', planned.every(i => !i.path), true);
eq('planned entries are listed for administrators', visibleGroups('admin').flatMap(g => g.items).filter(i => i.planned).map(i => i.label), []);
eq('a real page is never marked planned', SETTINGS.flatMap(g => g.items).filter(i => i.path).every(i => !i.planned && i.min), true);

// Which pages are part of Settings.
eq('the landing page', isSettingsPath('/settings'), true);
eq('integrations and a popup deep link', [isSettingsPath('/integrations'), isSettingsPath('/integrations/aws'), isSettingsPath('/integrations/github/settings')], [true, true, true]);
eq('secrets and people are settings; the audit log and rules moved to Security (note 048)', [isSettingsPath('/secrets'), isSettingsPath('/people'), isSettingsPath('/audit'), isSettingsPath('/approval-rules')], [true, true, false, false]);
eq('a query string is ignored', isSettingsPath('/integrations?x=1'), true);
eq('daily pages are not settings', ['/', '/pipelines', '/runs/abc', '/infrastructure', '/kubernetes', '/proposals', '/agents'].map(isSettingsPath), [false, false, false, false, false, false, false]);
eq('a path that only starts like a settings page is not one', isSettingsPath('/peoplex'), false);
eq('the personal account page does not make the gear active', isSettingsPath('/account'), false);

// The menu entry highlighted for a path: the most specific one.
eq('claude settings beats integrations', activeItem('/integrations/claude/settings').label, 'Assistant model');
eq('memory is a settings page', activeItem('/memory').label, 'Memory');
eq('memory counts as settings', isSettingsPath('/memory'), true);
eq('a connection address is Connections', activeItem('/integrations/aws').label, 'Connections');
eq('no entry for a daily page', activeItem('/pipelines'), null);

// The tabs of a Settings page are its group (note 062): the pages this role may open, never ones it may not.
eq('mcp servers sit in Connections with its siblings', activeGroup('/mcp-servers', 'admin').title, 'Connections');
eq('a developer gets only the siblings it may open', activeGroup('/secrets', 'developer').items.map(i => i.path), ['/integrations', '/secrets']);
eq('a page the role may not open has no group', activeGroup('/mcp-servers', 'developer'), null);
eq('a daily page has no group', activeGroup('/pipelines', 'admin'), null);
eq('a popup deep link is in Connections', activeGroup('/integrations/aws', 'developer').title, 'Connections');

// The search on the hub: every word must match the name or the note.
const mcp = SETTINGS.flatMap(g => g.items).find(i => i.path === '/mcp-servers');
eq('a name matches', matchesSearch(mcp, 'mcp'), true);
eq('a word from the note matches', matchesSearch(mcp, 'container'), true);
eq('every word must match', matchesSearch(mcp, 'mcp banana'), false);
eq('case and spaces are ignored', matchesSearch(mcp, '  MCP   Servers '), true);
eq('an empty search matches everything', matchesSearch(mcp, ''), true);

// The state shown under an entry.
const servers = [{ oauth: true }, { oauth: true, signed_in_at: '2026-12-01T00:00:00Z' }, { oauth: true, signed_in_at: '2026-12-01T00:00:00Z', sign_in_problem: 'expired' }, {}];
eq('servers that need sign-in are counted', settingState('/mcp-servers', { mcp: servers }), { text: '4 servers, 2 need sign-in', tone: 'warn' });
eq('all signed in is ok', settingState('/mcp-servers', { mcp: [{ oauth: true, signed_in_at: 'x' }] }), { text: '1 server', tone: 'ok' });
eq('no servers is idle', settingState('/mcp-servers', { mcp: [] }), { text: 'None yet', tone: 'idle' });
eq('not loaded shows nothing', settingState('/mcp-servers', { mcp: null }), null);
eq('secrets are counted', [settingState('/secrets', { secrets: 7 }), settingState('/secrets', { secrets: 0 }), settingState('/secrets', { secrets: null })], [{ text: '7 stored', tone: 'ok' }, { text: 'None yet', tone: 'idle' }, null]);
eq('a page with no state shows nothing', settingState('/people', { mcp: [], secrets: 1 }), null);

if (failed) process.exit(1);
console.log('ok');
`

func TestConsoleSettingsNav(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	src, err := uiFiles.ReadFile("ui/lib/settingsnav.js")
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "settingsnav.mjs"), src, 0o600); err != nil {
		t.Fatal(err)
	}
	test := filepath.Join(tmp, "cases.mjs")
	if err := os.WriteFile(test, []byte(settingsNavCases), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, test).CombinedOutput(); err != nil {
		t.Fatalf("settings nav cases failed:\n%s", out)
	}
}
