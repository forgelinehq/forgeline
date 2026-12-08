package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func firstRelevant(r []memScore) string {
	for _, s := range r {
		if s.Relevant {
			return s.ID
		}
	}
	return ""
}

func TestRecallFindsWhatWholeWordsMiss(t *testing.T) {
	docs := []memDoc{
		{ID: "deploy", Text: "We deploy the payments service to ECS every Friday."},
		{ID: "db", Text: "The staging database lives in ap-south-1."},
		{ID: "ci", Text: "Jenkins disk fills up from docker layers."},
		{ID: "k8s", Text: "The cluster has three nodes."},
	}
	for _, c := range []struct{ q, want, why string }{
		{"how is deploying the payment services done", "deploy", "endings: deploying, payment, services"},
		{"which cluster is the staging databases in, clustr?", "db", "a typo does not hide the rest"},
		{"ap-south", "db", "part of a name finds the name"},
		{"jenkins diskk", "ci", "a typo in a word"},
		{"ap-south-1", "db", "the whole name"},
		{"clustr", "k8s", "a typo that no word of the question gets right"},
	} {
		if got := firstRelevant(hybridRank(docs, c.q)); got != c.want {
			t.Errorf("%q: first match %q, want %q (%s)", c.q, got, c.want, c.why)
		}
	}
	for _, q := range []string{"kubernetes", "hello", "what is the weather"} {
		if got := firstRelevant(hybridRank(docs, q)); got != "" {
			t.Errorf("%q matched %q: a question that is about nothing here found something", q, got)
		}
	}
}

func TestRecallLetsUseBreakTiesButNeverBeatAMatch(t *testing.T) {
	docs := []memDoc{
		{ID: "popular", Text: "Prefers short answers", Boost: 1},
		{ID: "match", Text: "The payments service runs on ECS", Boost: 0},
	}
	if r := hybridRank(docs, "payments ecs"); r[0].ID != "match" {
		t.Errorf("a popular note outranked the one that matches: %+v", r)
	}
	tie := []memDoc{{ID: "a", Text: "payments runs here"}, {ID: "b", Text: "payments runs here too", Boost: 1}}
	if r := hybridRank(tie, "payments"); r[0].ID != "b" {
		t.Errorf("use did not break the tie: %+v", r)
	}
}

func TestEntitiesAreTheNamesInAText(t *testing.T) {
	for _, c := range []struct {
		text string
		want []string
	}{
		{"Dev01 means the clusters Cluster-bpdev01 and snap_app in ap-south-1.", []string{"dev01", "cluster-bpdev01", "snap_app", "ap-south-1"}},
		{"The team moved it to Mumbai. Then we ran on ECS and EKS.", []string{"mumbai", "ecs", "eks"}},
		{"See [[Payments Runbook]] and the CamelCaseThing.", []string{"payments runbook", "camelcasething"}},
		{"This is a plain sentence with nothing named in it. Today we deploy.", nil},
		{"- Notes\n- Dates like 2026-12-31 are not names", nil},
	} {
		got := entitiesOf(c.text)
		if strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("%q: %v, want %v", c.text, got, c.want)
		}
	}
	if got := entitiesOf(strings.Repeat("Dev01 Dev02 Dev03 Dev04 ", 30)); len(got) > maxEntities {
		t.Errorf("%d names from one item", len(got))
	}
}

func TestTheGraphConnectsItemsThatShareAName(t *testing.T) {
	docs := []memDoc{
		{ID: "a", Text: "Prod means the cluster Cluster-blue."},
		{ID: "c", Text: "Jenkins disk fills up."},
		{ID: "b", Text: "Restart steps: scale Cluster-blue to zero, then back."},
	}
	r := rankWithGraph(docs, "what is prod")
	if r[0].ID != "a" || !r[0].Relevant {
		t.Fatalf("ranking: %+v", r)
	}
	if r[1].ID != "b" || r[1].Relevant || r[1].Via != "a" {
		t.Errorf("the item that shares a name should follow, connected through a: %+v", r)
	}
	if r[2].ID != "c" || r[2].Via != "" {
		t.Errorf("an unconnected item was linked: %+v", r)
	}
	// A name in nearly every item connects nothing.
	var many []memDoc
	for i := 0; i < 15; i++ {
		many = append(many, memDoc{ID: string(rune('a' + i)), Text: "Uses Dev01 for everything"})
	}
	if got := buildMemGraph(many).expand([]string{"a"}, 5); len(got) != 0 {
		t.Errorf("a name in every item connected them: %+v", got)
	}
}

func TestDuplicatesAreTermsNotNumbers(t *testing.T) {
	if jaccard(termSet("Prefers short answers"), termSet("prefers short answer")) < duplicateJaccard {
		t.Error("the same note in other words is not a duplicate")
	}
	if jaccard(termSet("Run 1 failed on ECS"), termSet("Run 2 failed on ECS")) >= duplicateJaccard {
		t.Error("two runs were called one")
	}
}

func TestSimilarNotesAreRefusedAndDifferentOnesAreKept(t *testing.T) {
	m := newMCPHarness(t)
	m.dev.expect(201, "POST", "/v1/assistant/memory", map[string]any{"text": "The payments service runs on ECS in Mumbai"})
	if resp, body := m.dev.do("POST", "/v1/assistant/memory", map[string]any{"text": "payments service runs on ECS in Mumbai."}); resp.StatusCode != 400 || !strings.Contains(string(body), "says the same") {
		t.Errorf("a near copy was kept: %d %s", resp.StatusCode, body)
	}
	m.dev.expect(201, "POST", "/v1/assistant/memory", map[string]any{"text": "The payments service runs on EKS in Singapore"})
	// Another person may note the same thing: notes about a person are theirs.
	m.admin.expect(201, "POST", "/v1/assistant/memory", map[string]any{"text": "The payments service runs on ECS in Mumbai"})
}

func putFile(t *testing.T, c *browser, path, content string) {
	t.Helper()
	c.expect(200, "PUT", "/v1/assistant/memory/files", map[string]any{"path": path, "content": content})
}

func TestThePromptCarriesTheFilesThatMatchTheQuestion(t *testing.T) {
	m := newMCPHarness(t)
	putFile(t, m.dev, "/memories/me/dev01.md", "# Dev01\nDev01 means the ECS clusters Cluster-blue and Snap-App-dev01.\nRegion ap-south-1 (Mumbai).\nUnrelated line about lunch.")
	putFile(t, m.dev, "/memories/me/restart.md", "# Restart\nScale Cluster-blue to zero, then back to two.")
	putFile(t, m.dev, "/memories/me/lunch.md", "# Lunch\nThe canteen is on the third floor.")
	putFile(t, m.admin, "/memories/me/admins.md", "# Admin\nDev01 password rotation is on Mondays.")
	m.run(m.dev, map[string]any{"message": "what does dev01 mean?"})
	sys := m.lastSystem()
	block := sys[strings.Index(sys, "<memory>"):strings.Index(sys, "</memory>")]
	for _, want := range []string{"Memory files that match the question", "/memories/me/dev01.md:", "Dev01 means the ECS clusters", "Files connected to those by a name they share", "/memories/me/restart.md"} {
		if !strings.Contains(block, want) {
			t.Errorf("the block lacks %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, "canteen") || strings.Contains(block, "admins.md") || strings.Contains(block, "password rotation") {
		t.Errorf("a file that does not match, or someone else's, reached the prompt:\n%s", block)
	}
	// A file that was shown has been used.
	all, err := m.srv.allMemFiles(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	uses := map[string]int{}
	for _, f := range all {
		uses[f.Path] += f.Uses
	}
	if uses["/memories/me/dev01.md"] != 1 || uses["/memories/me/lunch.md"] != 0 {
		t.Errorf("uses = %v", uses)
	}
}

func TestPendingAndExpiredFilesAreNotPrefetched(t *testing.T) {
	m := newMCPHarness(t)
	m.memRun(m.dev,
		map[string]any{"command": "create", "path": "/memories/me/old.md", "file_text": "Dev01 meant the Mumbai cluster.", "valid_until": "2020-01-01"},
		map[string]any{"command": "create", "path": "/memories/me/now.md", "file_text": "Dev01 means the Singapore cluster."})
	r := results(m.run(m.dev, map[string]any{"message": "look"}, lookupReply("list_pipelines", map[string]string{}),
		mem(map[string]any{"command": "create", "path": "/memories/me/seen.md", "file_text": "Dev01 was seen in a pipeline log."})))
	if !strings.Contains(r[1], "until they keep it") {
		t.Fatalf("the file was not pending: %v", r)
	}
	m.run(m.dev, map[string]any{"message": "what is dev01?"})
	sys := m.lastSystem()
	block := sys[strings.Index(sys, "<memory>"):strings.Index(sys, "</memory>")]
	if !strings.Contains(block, "Singapore") {
		t.Errorf("the current file is missing:\n%s", block)
	}
	if strings.Contains(block, "Mumbai") || strings.Contains(block, "seen in a pipeline") {
		t.Errorf("an expired or unconfirmed file was carried into the prompt:\n%s", block)
	}
}

func TestTheGraphPageShowsOnlyWhatThePersonMaySee(t *testing.T) {
	m := newMCPHarness(t)
	putFile(t, m.dev, "/memories/me/dev01.md", "Dev01 means Cluster-blue in ap-south-1.")
	putFile(t, m.admin, "/memories/me/secret-plans.md", "Topsecretname is Cluster-blue too.")
	m.admin.expect(201, "POST", "/v1/assistant/memory", map[string]any{"text": "Production lives in ap-south-1", "about": "system"})
	m.dev.expect(201, "POST", "/v1/assistant/memory", map[string]any{"text": "Dev01 owner is the platform team"})
	m.dev.expect(201, "POST", "/v1/assistant/memory", map[string]any{"text": "A pending system idea about Dev01", "about": "system"}) // waits for an administrator

	// A file the assistant wrote after reading data the person did not type is not theirs until they keep it.
	all, _ := m.srv.allMemFiles(context.Background())
	var pend MemFile
	for _, f := range all {
		if f.Path == "/memories/me/dev01.md" {
			pend = f
		}
	}
	pend.ID, pend.Path, pend.Content, pend.Pending = "mf-pending", "/memories/me/unconfirmed.md", "Unconfirmedname is Cluster-blue.", true
	m.srv.docs.Put(context.Background(), kindMemFile, pend.ID, pend)

	var g MemGraphJSON
	json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/memory/graph", nil), &g)
	byName := map[string]MemEntityJSON{}
	for _, e := range g.Entities {
		byName[e.Name] = e
	}
	if len(byName["dev01"].Items) != 2 {
		t.Errorf("dev01 should be in the file and the note: %+v", byName["dev01"])
	}
	if len(byName["ap-south-1"].Items) != 2 {
		t.Errorf("ap-south-1 should join the file and the system note: %+v", byName["ap-south-1"])
	}
	raw, _ := json.Marshal(g)
	for _, bad := range []string{"secret-plans", "Topsecretname", "pending system idea", "unconfirmed", "Unconfirmedname"} {
		if strings.Contains(string(raw), bad) {
			t.Errorf("the graph showed %q, which this person may not see or which is unconfirmed: %s", bad, raw)
		}
	}
	// The first line of the list is the name in the most items.
	if len(g.Entities) < 2 || len(g.Entities[0].Items) < len(g.Entities[1].Items) {
		t.Errorf("not ordered by how many items mention a name: %+v", g.Entities)
	}
	// With memory off the graph is empty.
	m.admin.expect(200, "PUT", "/v1/assistant/memory/settings", map[string]any{"enabled": false})
	json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/memory/graph", nil), &g)
	if g.Enabled || len(g.Entities) != 0 {
		t.Errorf("memory is off but the graph is not empty: %+v", g)
	}
}

func TestLookAlikeFilesAreListedToMerge(t *testing.T) {
	m := newMCPHarness(t)
	putFile(t, m.dev, "/memories/me/a.md", "Jenkins disk fills up from docker layers and old backups on the agent")
	putFile(t, m.dev, "/memories/me/b.md", "Jenkins disk fills up from docker layers and old backups on the agents")
	putFile(t, m.dev, "/memories/me/c.md", "The canteen is on the third floor")
	var g MemGraphJSON
	json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/memory/graph", nil), &g)
	if len(g.Similar) != 1 {
		t.Fatalf("similar = %+v", g.Similar)
	}
	if got := []string{g.Similar[0][0].Label, g.Similar[0][1].Label}; !(got[0] == "/memories/me/a.md" && got[1] == "/memories/me/b.md" || got[1] == "/memories/me/a.md" && got[0] == "/memories/me/b.md") {
		t.Errorf("the pair is %v", got)
	}
}

func TestTheRelatedCommandFollowsNamesAndOnlyReads(t *testing.T) {
	m := newMCPHarness(t)
	putFile(t, m.dev, "/memories/me/dev01.md", "Dev01 means Cluster-blue.")
	putFile(t, m.dev, "/memories/me/restart.md", "Restart: scale Cluster-blue to zero.")
	putFile(t, m.dev, "/memories/me/lunch.md", "The canteen is on the third floor.")
	putFile(t, m.admin, "/memories/me/theirs.md", "Cluster-blue belongs to another team.")
	r := m.memRun(m.dev,
		map[string]any{"command": "related", "path": "/memories/me/dev01.md"},
		map[string]any{"command": "related", "query": "dev01"},
		map[string]any{"command": "related", "path": "/memories/me/lunch.md"},
		map[string]any{"command": "related", "path": "/memories/me/nope.md"},
		map[string]any{"command": "related"})
	if !strings.Contains(r[0], "/memories/me/restart.md") || strings.Contains(r[0], "lunch.md") || strings.Contains(r[0], "theirs.md") {
		t.Errorf("related to dev01.md: %q", r[0])
	}
	if !strings.Contains(r[1], "restart.md") {
		t.Errorf("related to a query: %q", r[1])
	}
	if !strings.Contains(r[2], "Nothing else") {
		t.Errorf("a file with no names: %q", r[2])
	}
	if !strings.Contains(r[3], "does not exist") || !strings.Contains(r[4], "needs a path or a query") {
		t.Errorf("bad arguments: %q %q", r[3], r[4])
	}
	if changesInPlanMode(lookupCall{Tool: memoryTool, Args: json.RawMessage(`{"command":"related","query":"x"}`)}) {
		t.Error("related counted as a change in plan mode")
	}
	if !changesInPlanMode(lookupCall{Tool: memoryTool, Args: json.RawMessage(`{"command":"create"}`)}) {
		t.Error("create no longer counts as a change in plan mode")
	}
}

func TestFilesThatAreUsedRankHigherButNothingIsDeletedForDisuse(t *testing.T) {
	now := time.Now()
	old := now.Add(-400 * 24 * time.Hour)
	used := now.Add(-time.Hour)
	if fileBoost(MemFile{Updated: old}, now) >= fileBoost(MemFile{Updated: old, Uses: 8, LastUsed: &used}, now) {
		t.Error("use did not lift a file")
	}
	m := newMCPHarness(t)
	putFile(t, m.dev, "/memories/me/ancient.md", "Dev01 was Mumbai.")
	all, _ := m.srv.allMemFiles(context.Background())
	f := all[0]
	f.Updated = old
	m.srv.docs.Put(context.Background(), kindMemFile, f.ID, f)
	m.run(m.dev, map[string]any{"message": "what is dev01?"})
	all, _ = m.srv.allMemFiles(context.Background())
	if len(all) != 1 {
		t.Error("a file was deleted for not being used: it may be the only record")
	}
}

func TestAFilesNameIsNotSomethingItLearned(t *testing.T) {
	m := newMCPHarness(t)
	putFile(t, m.dev, "/memories/me/dev01.md", "Dev01 means Cluster-blue.")
	var g MemGraphJSON
	json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/memory/graph", nil), &g)
	for _, e := range g.Entities {
		if strings.HasSuffix(e.Name, ".md") {
			t.Errorf("a file name became a name: %q", e.Name)
		}
	}
	if len(g.Entities) != 2 {
		t.Errorf("want dev01 and cluster-blue: %+v", g.Entities)
	}
}
