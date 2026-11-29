package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func saveBlueprintReply(spec map[string]any, id string) string {
	args := map[string]any{"action": "save_blueprint", "spec": spec}
	if id != "" {
		args["blueprint"] = id
	}
	return lookupReply("prepare_action", args)
}

func queueSpec(name string, days int) map[string]any {
	return map[string]any{"name": name, "target": map[string]any{"cloud": "aws", "account": "primary", "region": "ap-south-1"},
		"blocks": []any{map[string]any{"id": "orders", "kind": "queue", "name": "Incoming orders", "retention_days": days}}, "links": []any{}}
}

func TestTheAssistantSavesAndPreviewsABlueprintOnACardAndBuildsNothing(t *testing.T) {
	m := newMCPHarness(t)
	stub := &awsStub{}
	m.srv.run = stub.run
	tf := &fakeTofu{}
	m.srv.tofuRun = tf.run
	m.srv.cloud.setInterval(10 * time.Millisecond)
	m.admin.expect(200, "PUT", "/v1/integrations/aws", map[string]any{"enabled": true, "profile": "dev", "region": "ap-south-1"})
	count := func() int {
		var out struct{ Blueprints []BlueprintSummaryJSON }
		json.Unmarshal(m.dev.expect(200, "GET", "/v1/blueprints", nil), &out)
		return len(out.Blueprints)
	}

	m.run(m.dev, map[string]any{"message": "how"}, lookupReply("blueprint_format", map[string]any{}), "ok")
	if told := m.llm.lastUser(1); !strings.Contains(told, "retention_days") || !strings.Contains(told, "save_blueprint") {
		t.Errorf("format: %s", told)
	}

	// What is not a valid blueprint gets no card, and says why.
	extra := queueSpec("Orders", 4)
	extra["created_by"] = "someone"
	elsewhere := queueSpec("Orders", 4)
	elsewhere["target"].(map[string]any)["account"] = "nowhere"
	for name, c := range map[string]struct {
		spec map[string]any
		says string
	}{
		"an extra field":     {extra, "blueprint_format"},
		"a bad setting":      {queueSpec("Orders", 99), "retention"},
		"an unknown account": {elsewhere, "nowhere"},
	} {
		if cards := toolCards(t, m.run(m.dev, map[string]any{"message": "design"}, saveBlueprintReply(c.spec, ""), "ok")); len(cards) != 0 || !strings.Contains(m.llm.lastUser(1), c.says) {
			t.Errorf("%s: %v %s", name, cards, m.llm.lastUser(1))
		}
	}

	spec := queueSpec("Orders", 4)
	env := map[string]string{}
	for i := range 20 {
		env[fmt.Sprintf("SETTING_%02d", i)] = strings.Repeat("v", 600)
	}
	env["SETTING_19"] = "the end of it"
	spec["blocks"] = append(spec["blocks"].([]any), map[string]any{"id": "worker", "kind": "service", "name": "Worker", "image": "nginx:1.29", "cpu": 256, "memory": 512, "count": 1, "env": env})
	cards := toolCards(t, m.run(m.dev, map[string]any{"message": "design"}, saveBlueprintReply(spec, ""), "ok"))
	if len(cards) != 1 {
		t.Fatalf("cards = %v: %s", cards, m.llm.lastUser(1))
	}
	shown := cards[0].Detail + strings.Join(cards[0].Effects, "\n")
	for _, want := range []string{"Incoming orders", "retention_days", "primary", "Check: ", "Nothing in AWS changes", "different administrator", "the end of it"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the card does not say %q:\n%s", want, shown)
		}
	}
	// A second new blueprint is a second card, not a newer version of the first.
	other := toolCards(t, m.run(m.dev, map[string]any{"message": "design"}, saveBlueprintReply(queueSpec("Refunds", 4), ""), "ok"))
	if len(other) != 1 {
		t.Fatalf("cards = %v", other)
	}
	if count() != 0 || len(tf.calls) != 0 {
		t.Fatal("something happened before Confirm")
	}
	out := string(m.dev.expect(200, "POST", "/v1/assistant/actions/"+cards[0].ID+"/confirm", map[string]any{}))
	if !strings.Contains(out, "started its preview") || !strings.Contains(out, "/design/bp-") || count() != 1 {
		t.Fatalf("confirm = %s", out)
	}
	view := func(card string) RunViewJSON {
		t.Helper()
		var v RunViewJSON
		waitFor(t, "the preview", func() bool {
			v = RunViewJSON{}
			json.Unmarshal(m.dev.expect(200, "GET", "/v1/assistant/actions/"+card+"/run", nil), &v)
			return v.Status != "running"
		})
		return v
	}
	v := view(cards[0].ID)
	if v.Status != "succeeded" || !strings.Contains(v.Title, "nothing built") || len(v.Steps) == 0 || v.Steps[0].Status != "to add" {
		t.Fatalf("view = %+v", v)
	}
	for _, c := range tf.calls {
		if strings.HasPrefix(c, "apply") {
			t.Fatal("it applied")
		}
	}
	id := strings.Split(strings.Split(v.Link, "/design/")[1], "?")[0]
	if aud := string(m.admin.expect(200, "GET", "/v1/audit?action=blueprint.create", nil)); !strings.Contains(aud, "written by the assistant") {
		t.Error("the audit log does not say the assistant wrote it")
	}

	// A change keeps the places on the canvas, shows what differs, and does not move the blueprint.
	var saved BlueprintJSON
	json.Unmarshal(m.dev.expect(200, "GET", "/v1/blueprints/"+id, nil), &saved)
	body := queueSpec("Orders", 4)
	body["revision"] = 1
	body["blocks"].([]any)[0].(map[string]any)["x"] = 480
	m.dev.expect(200, "PUT", "/v1/blueprints/"+id, body)
	moved := queueSpec("Orders", 4)
	moved["target"].(map[string]any)["region"] = "eu-west-1"
	if cards := toolCards(t, m.run(m.dev, map[string]any{"message": "move"}, saveBlueprintReply(moved, id), "ok")); len(cards) != 0 {
		t.Error("the assistant moved a blueprint")
	}
	if cards := toolCards(t, m.run(m.dev, map[string]any{"message": "edit"}, saveBlueprintReply(queueSpec("Orders", 7), "bp-missing"), "ok")); len(cards) != 0 || !strings.Contains(m.llm.lastUser(1), "to make a new one") {
		t.Errorf("a missing blueprint: %s", m.llm.lastUser(1))
	}
	change := queueSpec("", 7)
	delete(change, "target")
	cards = toolCards(t, m.run(m.dev, map[string]any{"message": "keep longer"}, saveBlueprintReply(change, id), "ok"))
	if len(cards) != 1 || !strings.Contains(cards[0].Effects[0], "revision 2") || !strings.Contains(cards[0].Effects[1], "Incoming orders") || strings.HasPrefix(cards[0].Effects[1], "Check: ") {
		t.Fatalf("cards = %+v: %s", cards, m.llm.lastUser(1))
	}
	// Someone else saves first: the card is of an older revision and does nothing.
	body["revision"] = 2
	m.admin.expect(200, "PUT", "/v1/blueprints/"+id, body)
	m.dev.expect(409, "POST", "/v1/assistant/actions/"+cards[0].ID+"/confirm", map[string]any{})
	cards = toolCards(t, m.run(m.dev, map[string]any{"message": "keep longer"}, saveBlueprintReply(change, id), "ok"))
	m.dev.expect(200, "POST", "/v1/assistant/actions/"+cards[0].ID+"/confirm", map[string]any{})
	if v := view(cards[0].ID); v.Status != "succeeded" {
		t.Fatalf("view = %+v", v)
	}
	json.Unmarshal(m.dev.expect(200, "GET", "/v1/blueprints/"+id, nil), &saved)
	if saved.Revision != 4 || saved.Name != "Orders" || saved.Blocks[0].RetentionDays != 7 || saved.Blocks[0].X != 480 {
		t.Errorf("saved = %+v", saved)
	}
	// A preview of a later version is not what an earlier card saved.
	first := toolCards(t, m.run(m.dev, map[string]any{"message": "x"}, saveBlueprintReply(queueSpec("Orders", 5), id), "ok"))
	m.dev.expect(200, "POST", "/v1/assistant/actions/"+first[0].ID+"/confirm", map[string]any{})
	view(first[0].ID)
	if v := view(cards[0].ID); v.Status != "waiting" || !strings.Contains(v.Waiting, "no preview of this version") {
		t.Errorf("an old card shows a newer preview: %+v", v)
	}

	// Nor is a preview of removing it.
	var stored storedPlan
	if err := m.srv.docs.Get(t.Context(), kindBPPlan, id, &stored); err != nil {
		t.Fatal(err)
	}
	if v := view(first[0].ID); v.Status != "succeeded" {
		t.Fatalf("view = %+v", v)
	}
	stored.Removal = "keep-data"
	if err := m.srv.docs.Put(t.Context(), kindBPPlan, id, stored); err != nil {
		t.Fatal(err)
	}
	if v := view(first[0].ID); v.Status != "waiting" {
		t.Errorf("a removal preview is shown as this card's: %+v", v)
	}

	// A service the AI may not change: no card, and a card made before the switch does nothing.
	made := toolCards(t, m.run(m.dev, map[string]any{"message": "design"}, saveBlueprintReply(queueSpec("Returns", 4), ""), "ok"))
	m.admin.expect(200, "PUT", "/v1/integrations/aws/services", map[string]any{"off": []string{"sqs"}, "read_only": []string{}})
	n := count()
	m.dev.expect(403, "POST", "/v1/assistant/actions/"+made[0].ID+"/confirm", map[string]any{})
	if cards := toolCards(t, m.run(m.dev, map[string]any{"message": "design"}, saveBlueprintReply(queueSpec("Another", 4), ""), "ok")); len(cards) != 0 || count() != n {
		t.Errorf("a switched-off service: %v", cards)
	}
}
