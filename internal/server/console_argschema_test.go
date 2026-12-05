package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestArgSchemaParse(t *testing.T) {
	for _, c := range []struct {
		name, schema, wantErr string
	}{
		{"simple", `{"type":"object","properties":{"a":{"type":"string"},"n":{"type":"integer"}},"required":["a"]}`, ""},
		{"list of text", `{"type":"object","properties":{"fields":{"type":"array","items":{"type":"string","enum":["id","name"]}}}}`, ""},
		{"list without items", `{"type":"object","properties":{"f":{"type":"array"}}}`, ""},
		{"list of objects", `{"type":"object","properties":{"f":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}}}}`, ""},
		{"list of lists", `{"type":"object","properties":{"f":{"type":"array","items":{"type":"array","items":{"type":"string"}}}}}`, ""},
		{"object argument", `{"type":"object","properties":{"o":{"type":"object"}}}`, ""},
		{"no type", `{"type":"object","properties":{"o":{}}}`, ""},
		{"a type we do not know", `{"type":"object","properties":{"o":{"type":"null"}}}`, `unsupported type "null"`},
		{"too deep", `{"type":"object","properties":{"a":{"type":"object","properties":{"b":{"type":"object","properties":{"c":{"type":"object","properties":{"d":{"type":"object","properties":{"e":{"type":"object","properties":{"f":{"type":"string"}}}}}}}}}}}}}`, "levels deep"},
		{"undeclared required inside", `{"type":"object","properties":{"o":{"type":"object","required":["x"]}}}`, "not declared"},
		{"undeclared required", `{"type":"object","properties":{},"required":["x"]}`, "not declared"},
		{"not an object", `{"type":"string"}`, "must be"},
	} {
		_, err := parseArgSchema(json.RawMessage(c.schema))
		if c.wantErr == "" && err != nil || c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.wantErr)
		}
	}
}

func TestArgSchemaCheck(t *testing.T) {
	sc, err := parseArgSchema(json.RawMessage(`{"type":"object","properties":{
		"repo":{"type":"string","maxLength":10},
		"page":{"type":"integer","minimum":1,"maximum":5},
		"state":{"type":"string","enum":["open","closed"]},
		"fields":{"type":"array","maxItems":3,"items":{"type":"string","enum":["id","name","url"]}},
		"ids":{"type":"array","items":{"type":"integer"}}},"required":["repo"]}`))
	if err != nil {
		t.Fatal(err)
	}
	many := make([]any, maxArgItems+1)
	for i := range many {
		many[i] = float64(i)
	}
	for _, c := range []struct {
		name    string
		args    map[string]any
		wantErr string
	}{
		{"fine", map[string]any{"repo": "x", "page": 2.0, "state": "open", "fields": []any{"id", "url"}, "ids": []any{1.0, 2.0}}, ""},
		{"missing required", map[string]any{"page": 2.0}, "is required"},
		{"unknown", map[string]any{"repo": "x", "owner": "y"}, "unknown argument"},
		{"too long", map[string]any{"repo": "abcdefghijk"}, "too long"},
		{"below minimum", map[string]any{"repo": "x", "page": 0.0}, "out of range"},
		{"above maximum", map[string]any{"repo": "x", "page": 6.0}, "out of range"},
		{"not an integer", map[string]any{"repo": "x", "page": 1.5}, "must be a integer"},
		{"not in enum", map[string]any{"repo": "x", "state": "merged"}, "allowed values"},
		{"list is text", map[string]any{"repo": "x", "fields": "id"}, "must be a list"},
		{"item not in enum", map[string]any{"repo": "x", "fields": []any{"id", "secret"}}, `"fields" item 1 is not one of the allowed values ("id", "name", "url")`},
		{"item wrong type", map[string]any{"repo": "x", "ids": []any{1.0, "2"}}, `"ids" item 1 must be a integer`},
		{"object item", map[string]any{"repo": "x", "ids": []any{map[string]any{"a": 1.0}}}, "must be a integer"},
		{"over maxItems", map[string]any{"repo": "x", "fields": []any{"id", "id", "id", "id"}}, "too many items"},
		{"over the cap", map[string]any{"repo": "x", "ids": many}, "too many items"},
	} {
		err := sc.checkArgs(c.args)
		if c.wantErr == "" && err != nil || c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.wantErr)
		}
	}
	if h := argHelp(sc); !strings.Contains(h, `"fields":[string]`) {
		t.Errorf("argHelp = %s", h)
	}
}

func TestArgSchemaNestedValues(t *testing.T) {
	sc, err := parseArgSchema(json.RawMessage(`{"type":"object","properties":{
		"inputs":{"type":"object","additionalProperties":true},
		"anything":{},
		"objects":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"n":{"type":"integer"}},"required":["id"],"additionalProperties":false}},
		"strict":{"type":"object","properties":{"a":{"type":"string"}},"additionalProperties":false},
		"cloud":{"type":"string"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	deep := map[string]any{"v": "x"}
	for i := 0; i < maxArgDepth+1; i++ {
		deep = map[string]any{"v": deep}
	}
	wide := map[string]any{}
	for i := 0; i <= maxArgKeys; i++ {
		wide[strings.Repeat("k", 1)+string(rune('a'+i%26))+string(rune('a'+i/26))] = 1.0
	}
	grid := make([]any, maxArgItems)
	for i := range grid {
		grid[i] = many100()
	}
	var many []any
	for i := 0; i < maxArgItems; i++ {
		many = append(many, map[string]any{"id": "x", "n": 1.0})
	}
	for _, c := range []struct {
		name    string
		args    map[string]any
		wantErr string
	}{
		{"free-form object", map[string]any{"inputs": map[string]any{"issueIdOrKey": "A-1", "fields": []any{"summary"}, "limit": 5.0}}, ""},
		{"any value", map[string]any{"anything": []any{"a", 1.0, true, nil, map[string]any{"b": "c"}}}, ""},
		{"list of objects", map[string]any{"objects": []any{map[string]any{"id": "a", "n": 2.0}}}, ""},
		{"object missing a required name", map[string]any{"objects": []any{map[string]any{"n": 2.0}}}, `needs "id"`},
		{"object name of the wrong type", map[string]any{"objects": []any{map[string]any{"id": 5.0}}}, "must be text"},
		{"an undeclared name where none are allowed", map[string]any{"objects": []any{map[string]any{"id": "a", "extra": "b"}}}, "unknown name"},
		{"strict object", map[string]any{"strict": map[string]any{"b": "c"}}, "unknown name"},
		{"object given text", map[string]any{"inputs": "x"}, "must be an object"},
		{"nested too deeply", map[string]any{"inputs": deep}, "nested too deeply"},
		{"object with too many names", map[string]any{"inputs": wide}, "too many names"},
		{"too many values in all", map[string]any{"anything": grid}, "too many values"},
		{"a value that is not plain", map[string]any{"anything": func() {}}, "does not pass on"},
		{"long text inside", map[string]any{"inputs": map[string]any{"s": strings.Repeat("x", 2001)}}, "too long"},
	} {
		err := sc.checkArgs(c.args)
		if c.wantErr == "" && err != nil || c.wantErr != "" && (err == nil || !strings.Contains(err.Error(), c.wantErr)) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.wantErr)
		}
	}
}

func many100() []any {
	l := make([]any, maxArgItems)
	for i := range l {
		l[i] = float64(i)
	}
	return l
}
