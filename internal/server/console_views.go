package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Answers that are views (design note 065). In a chat, a tool result that holds records is kept as a dataset. The model is
// told its id and its shape, and may answer with a ```forgeline-view block naming it. The server checks the block against
// the types below and attaches the rows; the console draws the view from text nodes.

const (
	viewFence       = "```forgeline-view"
	maxDatasetRows  = 500 // rows kept of one result
	maxViewRows     = 200 // rows sent with one view
	maxDatasetField = 24  // fields kept of one result
	maxViewValue    = 300 // characters of one value
	maxViews        = 4   // views in one answer
	maxViewActions  = 4
	maxDatasets     = 12 // datasets kept for one answer
	maxEnumValues   = 12 // distinct values for a field to count as an enum
)

// Field kinds, as the server reads them from the values.
const (
	kindID    = "id"
	kindTitle = "title"
	kindText  = "text"
	kindEnum  = "enum"
	kindDate  = "date"
	kindURL   = "url"
	kindNum   = "number"
	kindBool  = "bool"
)

// dataField is one column of a dataset.
type dataField struct {
	Name   string   `json:"name"`
	Kind   string   `json:"kind"`
	Values []string `json:"values,omitempty"` // an enum's values, most common first
}

// dataset is what one tool returned, as rows of scalar values (string, float64 or bool).
type dataset struct {
	ID     string
	Tool   string
	Fields []dataField
	Rows   []map[string]any
	Total  int // rows in the result, before the cap
}

func (d *dataset) field(name string) (dataField, bool) {
	for _, f := range d.Fields {
		if f.Name == name {
			return f, true
		}
	}
	return dataField{}, false
}

// viewBook holds the datasets of one answer. It is in the context of a chat only.
type viewBook struct {
	mu   sync.Mutex
	sets []*dataset
}

type viewBookKey struct{}

func viewBookFrom(ctx context.Context) *viewBook {
	b, _ := ctx.Value(viewBookKey{}).(*viewBook)
	return b
}

func (b *viewBook) get(id string) *dataset {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, d := range b.sets {
		if d.ID == id {
			return d
		}
	}
	return nil
}

// keep reads a tool result and, when it holds records, keeps them and returns the note that tells the model about them.
func (b *viewBook) keep(tool, out string) string {
	if b == nil {
		return ""
	}
	d := readDataset(out)
	if d == nil {
		return ""
	}
	b.mu.Lock()
	if len(b.sets) >= maxDatasets {
		b.mu.Unlock()
		return ""
	}
	d.ID = "ds_" + strconv.Itoa(len(b.sets)+1)
	d.Tool = tool
	b.sets = append(b.sets, d)
	b.mu.Unlock()
	return datasetNote(d)
}

// datasetNote describes a dataset to the model. Field names and enum values come from untrusted data, so only names and
// values of a safe shape are written; the rest are left out.
func datasetNote(d *dataset) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "\n[Forgeline kept this result as dataset %s: %d rows", d.ID, d.Total)
	if d.Total > len(d.Rows) {
		fmt.Fprintf(&sb, ", the first %d kept", len(d.Rows))
	}
	sb.WriteString(". Fields: ")
	for i, f := range d.Fields {
		if i > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(f.Name + " (" + f.Kind)
		if f.Kind == kindEnum && len(f.Values) > 0 {
			var vs []string
			for _, v := range f.Values {
				if safeNoteValue.MatchString(v) {
					vs = append(vs, v)
				}
			}
			if len(vs) > 0 {
				sb.WriteString(": " + strings.Join(vs, ", "))
			}
		}
		sb.WriteString(")")
	}
	sb.WriteString(". You can show it in your answer with a forgeline-view block.]")
	return sb.String()
}

var (
	safeFieldName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.\-]{0,39}$`)
	safeNoteValue = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _./:\-]{0,29}$`)
	idName        = regexp.MustCompile(`(?i)(^|[._])(id|key|arn|sha|number|num|ref)$`)
	idValue       = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,14}-\d+$|^#?\d{1,10}$|^arn:|^[a-z]{1,6}-[0-9a-f]{6,}$`)
	titleName     = regexp.MustCompile(`(?i)(^|[._])(summary|title|name|subject|message|headline)$`)
	numericString = regexp.MustCompile(`^-?\d+(\.\d+)?$`)
)

// readDataset finds the records in a tool result: a JSON list of objects, the longest such list inside an object, or one
// object with several plain fields. Anything else is not a dataset.
func readDataset(out string) *dataset {
	v, ok := firstJSON(out)
	if !ok {
		return nil
	}
	var recs []map[string]any
	if list := longestRecordList(v, 0); len(list) > 0 {
		recs = list
	} else if m, ok := v.(map[string]any); ok {
		recs = []map[string]any{m}
	}
	if len(recs) == 0 {
		return nil
	}
	total := len(recs)
	if len(recs) > maxDatasetRows {
		recs = recs[:maxDatasetRows]
	}
	rows := make([]map[string]any, 0, len(recs))
	var order []string
	seen := map[string]int{}
	for _, r := range recs {
		flat := map[string]any{}
		flatten(flat, "", r, 0)
		for k := range flat {
			if _, ok := seen[k]; !ok {
				order = append(order, k)
			}
			seen[k]++
		}
		rows = append(rows, flat)
	}
	sort.Strings(order)
	// Keep fields most rows have, in the order they first appear, and give each a short name where that is unambiguous.
	var keep []string
	for _, k := range order {
		if seen[k]*5 >= len(rows) && safeFieldName.MatchString(k) {
			keep = append(keep, k)
		}
	}
	if len(keep) > maxDatasetField {
		sort.SliceStable(keep, func(i, j int) bool { return seen[keep[i]] > seen[keep[j]] })
		keep = keep[:maxDatasetField]
	}
	if len(keep) == 0 || (len(recs) == 1 && len(keep) < 2) {
		return nil
	}
	short := shortNames(keep)
	d := &dataset{Total: total}
	for _, k := range keep {
		d.Fields = append(d.Fields, dataField{Name: short[k]})
	}
	for _, r := range rows {
		row := map[string]any{}
		for _, k := range keep {
			if v, ok := r[k]; ok {
				row[short[k]] = v
			}
		}
		d.Rows = append(d.Rows, row)
	}
	addBrowseLinks(d)
	for i := range d.Fields {
		d.Fields[i] = classify(d.Fields[i].Name, d.Rows)
	}
	markTitle(d.Fields)
	// The order the model reads them in: what names a row, then what describes it.
	rank := map[string]int{kindID: 0, kindTitle: 1, kindEnum: 2, kindDate: 3, kindNum: 4, kindBool: 5, kindText: 6, kindURL: 7}
	sort.SliceStable(d.Fields, func(i, j int) bool { return rank[d.Fields[i].Kind] < rank[d.Fields[j].Kind] })
	return d
}

// firstJSON decodes the first JSON value in the text; tool results often start with a line of prose.
func firstJSON(out string) (any, bool) {
	s := strings.TrimSpace(out)
	for tries := 0; tries < 3 && s != ""; tries++ {
		i := strings.IndexAny(s, "[{")
		if i < 0 {
			return nil, false
		}
		dec := json.NewDecoder(strings.NewReader(s[i:]))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err == nil {
			return v, true
		}
		s = s[i+1:]
	}
	return nil, false
}

// longestRecordList is the longest list of objects in v, looking three levels down.
func longestRecordList(v any, depth int) []map[string]any {
	switch t := v.(type) {
	case []any:
		var recs []map[string]any
		for _, e := range t {
			if m, ok := e.(map[string]any); ok {
				recs = append(recs, m)
			}
		}
		if len(recs) == 1 && depth < 3 {
			// One wrapper record (Cost Explorer's ResultsByTime) may hold the real list.
			if inner := longestRecordList(recs[0], depth+1); len(inner) > 1 {
				return inner
			}
		}
		if len(recs) > 0 && len(recs)*2 >= len(t) {
			return recs
		}
	case map[string]any:
		if depth >= 3 {
			return nil
		}
		var best []map[string]any
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if l := longestRecordList(t[k], depth+1); len(l) > len(best) {
				best = l
			}
		}
		return best
	}
	return nil
}

// nameOf is the readable value of a small object such as Jira's {"name": "In Progress", "id": "3"}.
func nameOf(m map[string]any) (string, bool) {
	for _, k := range []string{"name", "displayName", "value", "title", "login", "label"} {
		if s, ok := m[k].(string); ok && s != "" {
			return s, true
		}
	}
	return "", false
}

// flatten turns a record into dotted keys with scalar values. A small named object becomes its name; a list of scalars or
// of named objects becomes one comma-separated value; other lists are left out.
func flatten(out map[string]any, prefix string, m map[string]any, depth int) {
	for k, v := range m {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		switch t := v.(type) {
		case nil:
		case map[string]any:
			if len(t) <= 12 {
				if n, ok := nameOf(t); ok {
					out[key] = cutValue(n)
					continue
				}
			}
			if depth < 3 {
				flatten(out, key, t, depth+1)
			}
		case []any:
			var parts []string
			for _, e := range t {
				switch x := e.(type) {
				case string:
					parts = append(parts, x)
				case json.Number:
					parts = append(parts, x.String())
				case map[string]any:
					if n, ok := nameOf(x); ok {
						parts = append(parts, n)
					}
				}
			}
			if len(parts) > 0 {
				out[key] = cutValue(strings.Join(parts, ", "))
			}
		default:
			if s := scalar(v); s != nil {
				out[key] = s
			}
		}
	}
}

func cutValue(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\x00", "")
	if len(s) > maxViewValue {
		s = truncate(s, maxViewValue)
	}
	return s
}

func scalar(v any) any {
	switch t := v.(type) {
	case string:
		return cutValue(t)
	case json.Number:
		if f, err := t.Float64(); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			return f
		}
	case float64:
		return t
	case bool:
		return t
	}
	return nil
}

// shortNames gives each flattened key its last segment when no other key ends the same way, and drops a "fields." prefix.
func shortNames(keys []string) map[string]string {
	count := map[string]int{}
	last := func(k string) string { return k[strings.LastIndex(k, ".")+1:] }
	for _, k := range keys {
		count[last(k)]++
	}
	out := map[string]string{}
	used := map[string]bool{}
	for _, k := range keys {
		n := k
		if l := last(k); count[l] == 1 && l != "" {
			n = l
		}
		if used[n] {
			n = k
		}
		used[n] = true
		out[k] = n
	}
	return out
}

// Dates as APIs write them: Jira's zone without a colon, and some connectors without seconds.
var dateLayouts = []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999999-0700", "2006-01-02T15:04:05-0700",
	"2006-01-02T15:04-0700", "2006-01-02T15:04Z07:00", "2006-01-02T15:04", "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"}

func parseDate(s string) (time.Time, bool) {
	if len(s) < 10 || len(s) > 40 {
		return time.Time{}, false
	}
	for _, l := range dateLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// classify reads a field's kind from its name and values. Numbers written as strings become numbers.
func classify(name string, rows []map[string]any) dataField {
	f := dataField{Name: name, Kind: kindText}
	var strs []string
	nums, bools, n := 0, 0, 0
	for _, r := range rows {
		v, ok := r[name]
		if !ok {
			continue
		}
		n++
		switch t := v.(type) {
		case float64:
			nums++
		case bool:
			bools++
		case string:
			strs = append(strs, t)
		}
	}
	if n == 0 {
		return f
	}
	switch {
	case bools == n:
		f.Kind = kindBool
		return f
	case nums == n:
		f.Kind = kindNum
		if idName.MatchString(name) {
			f.Kind = kindID
		}
		return f
	case len(strs) != n:
		return f
	}
	all := func(ok func(string) bool) bool {
		for _, s := range strs {
			if !ok(s) {
				return false
			}
		}
		return true
	}
	switch {
	case all(func(s string) bool { _, ok := parseDate(s); return ok }):
		f.Kind = kindDate
	case all(func(s string) bool { return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") }):
		f.Kind = kindURL
	case all(func(s string) bool { return numericString.MatchString(s) }):
		f.Kind = kindNum
		for _, r := range rows {
			if s, ok := r[name].(string); ok {
				x, _ := strconv.ParseFloat(s, 64)
				r[name] = x
			}
		}
	case idName.MatchString(name) || all(func(s string) bool { return idValue.MatchString(s) }):
		f.Kind = kindID
	default:
		counts := map[string]int{}
		long := 0
		for _, s := range strs {
			counts[s]++
			long += len(s)
		}
		if len(counts) <= maxEnumValues && len(strs) >= 3 && len(counts) < len(strs) && long/len(strs) <= 30 {
			f.Kind = kindEnum
			for v := range counts {
				f.Values = append(f.Values, v)
			}
			sort.Slice(f.Values, func(i, j int) bool {
				if counts[f.Values[i]] != counts[f.Values[j]] {
					return counts[f.Values[i]] > counts[f.Values[j]]
				}
				return f.Values[i] < f.Values[j]
			})
		}
	}
	return f
}

// markTitle makes the best text field the title: one named like a title, else the first longer text.
func markTitle(fields []dataField) {
	for i, f := range fields {
		if f.Kind == kindText && titleName.MatchString(f.Name) {
			fields[i].Kind = kindTitle
			return
		}
	}
	for i, f := range fields {
		if f.Kind == kindText {
			fields[i].Kind = kindTitle
			return
		}
	}
}

// --- the view spec, as the model writes it ---

// viewSpec is one ```forgeline-view block. Unknown keys are refused.
type viewSpec struct {
	View    string       `json:"view"` // list, table, stats, chart, timeline or detail
	Data    string       `json:"data"`
	Title   string       `json:"title,omitempty"`
	Columns []viewColumn `json:"columns,omitempty"`
	GroupBy []string     `json:"groupBy,omitempty"` // the first is the default; the others are offered
	Sort    *viewSort    `json:"sort,omitempty"`
	Dim     *viewDim     `json:"dim,omitempty"`
	Stats   []viewStat   `json:"stats,omitempty"`
	Chart   *viewChart   `json:"chart,omitempty"`
	Time    string       `json:"time,omitempty"` // a timeline's date field
	Actions []string     `json:"actions,omitempty"`
}

type viewColumn struct {
	Field string `json:"field"`
	As    string `json:"as,omitempty"`    // text, title, id, badge, chip, age, date, number, money, link
	Label string `json:"label,omitempty"` // the column heading
	Link  string `json:"link,omitempty"`  // a url field, or a template such as https://site/browse/{key}
}

type viewSort struct {
	Field string `json:"field"`
	Desc  bool   `json:"desc,omitempty"`
}

type viewDim struct {
	Field         string `json:"field"`
	OlderThanDays int    `json:"olderThanDays"`
}

type viewWhere struct {
	Field         string   `json:"field"`
	In            []string `json:"in,omitempty"`
	OlderThanDays int      `json:"olderThanDays,omitempty"`
}

type viewStat struct {
	Label string     `json:"label"`
	Op    string     `json:"op,omitempty"` // count (the default), sum, avg, min or max
	Field string     `json:"field,omitempty"`
	Where *viewWhere `json:"where,omitempty"`
	As    string     `json:"as,omitempty"` // number or money
	Value float64    `json:"value"`        // worked out by the server
}

type viewChart struct {
	X  string `json:"x"` // the label field
	Y  string `json:"y"` // the number field; empty counts rows per label
	As string `json:"as,omitempty"`
}

// shownView is a checked view with the rows it shows, as it is sent to the console and saved with the answer.
type shownView struct {
	viewSpec
	Source string           `json:"source,omitempty"` // the tool the data came from
	Fields []dataField      `json:"fields,omitempty"`
	Rows   []map[string]any `json:"rows,omitempty"`
	Total  int              `json:"total,omitempty"`
	Error  string           `json:"error,omitempty"` // why the block could not be shown
}

var (
	viewKinds   = map[string]bool{"list": true, "table": true, "stats": true, "chart": true, "timeline": true, "detail": true}
	columnKinds = map[string]bool{"": true, "text": true, "title": true, "id": true, "badge": true, "chip": true, "age": true, "date": true, "number": true, "money": true, "link": true}
	statOps     = map[string]bool{"": true, "count": true, "sum": true, "avg": true, "min": true, "max": true}
	templateVar = regexp.MustCompile(`\{([A-Za-z0-9_.\-]{1,40})\}`)
)

// viewBlocks are the specs in an answer, in order.
func viewBlocks(reply string) []string {
	var out []string
	rest := reply
	for {
		i := strings.Index(rest, viewFence)
		if i < 0 {
			return out
		}
		body := rest[i+len(viewFence):]
		if nl := strings.IndexByte(body, '\n'); nl >= 0 {
			body = body[nl+1:]
		} else {
			body = ""
		}
		end := strings.Index(body, "\n```")
		if end < 0 {
			out = append(out, body)
			return out
		}
		out = append(out, body[:end])
		rest = body[end+4:]
	}
}

// resolveViews checks every view block in an answer against the datasets of this answer. Each block gives one entry, in
// order, so the console can put each where its block was; a block that fails carries the reason.
func resolveViews(book *viewBook, reply string) []shownView {
	blocks := viewBlocks(reply)
	if len(blocks) == 0 || book == nil {
		return nil
	}
	var out []shownView
	for i, b := range blocks {
		if i >= maxViews {
			out = append(out, shownView{Error: fmt.Sprintf("only %d views are shown in one answer", maxViews)})
			continue
		}
		v, err := resolveView(book, b)
		if err != nil {
			out = append(out, shownView{Error: err.Error()})
			continue
		}
		out = append(out, v)
	}
	return out
}

func resolveView(book *viewBook, raw string) (shownView, error) {
	var spec viewSpec
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return shownView{}, fmt.Errorf("the view is not valid: %v", err)
	}
	if !viewKinds[spec.View] {
		return shownView{}, fmt.Errorf("view: unknown kind %q", spec.View)
	}
	d := book.get(spec.Data)
	if d == nil {
		return shownView{}, fmt.Errorf("data: no dataset %q in this answer", spec.Data)
	}
	spec.Title = truncate(strings.TrimSpace(spec.Title), 120)
	used := map[string]bool{}
	need := func(where, name string) error {
		if _, ok := d.field(name); !ok {
			return fmt.Errorf("%s: unknown field %q", where, name)
		}
		used[name] = true
		return nil
	}
	for i := range spec.Columns {
		c := &spec.Columns[i]
		where := fmt.Sprintf("columns[%d]", i)
		if err := need(where+".field", c.Field); err != nil {
			return shownView{}, err
		}
		if !columnKinds[c.As] {
			return shownView{}, fmt.Errorf("%s.as: unknown kind %q", where, c.As)
		}
		c.Label = truncate(c.Label, 40)
		if c.Link != "" {
			if err := checkViewLink(d, c.Link, used); err != nil {
				return shownView{}, fmt.Errorf("%s.link: %v", where, err)
			}
		}
	}
	if len(spec.Columns) > 10 {
		return shownView{}, errors.New("columns: at most 10")
	}
	for i, g := range spec.GroupBy {
		if err := need(fmt.Sprintf("groupBy[%d]", i), g); err != nil {
			return shownView{}, err
		}
	}
	if spec.Sort != nil {
		if err := need("sort.field", spec.Sort.Field); err != nil {
			return shownView{}, err
		}
	}
	if spec.Dim != nil {
		if err := need("dim.field", spec.Dim.Field); err != nil {
			return shownView{}, err
		}
	}
	if spec.Time != "" {
		if err := need("time", spec.Time); err != nil {
			return shownView{}, err
		}
	}
	if spec.Chart != nil {
		if err := need("chart.x", spec.Chart.X); err != nil {
			return shownView{}, err
		}
		if spec.Chart.Y != "" {
			if err := need("chart.y", spec.Chart.Y); err != nil {
				return shownView{}, err
			}
		}
	} else if spec.View == "chart" {
		return shownView{}, errors.New("chart: a chart view needs chart.x")
	}
	if spec.View == "timeline" && spec.Time == "" {
		return shownView{}, errors.New("time: a timeline needs the date field")
	}
	if len(spec.Stats) > 6 {
		return shownView{}, errors.New("stats: at most 6")
	}
	for i := range spec.Stats {
		st := &spec.Stats[i]
		where := fmt.Sprintf("stats[%d]", i)
		if !statOps[st.Op] {
			return shownView{}, fmt.Errorf("%s.op: unknown %q", where, st.Op)
		}
		if st.Op != "" && st.Op != "count" {
			if err := need(where+".field", st.Field); err != nil {
				return shownView{}, err
			}
		}
		if st.Where != nil {
			if err := need(where+".where.field", st.Where.Field); err != nil {
				return shownView{}, err
			}
		}
		st.Label = truncate(st.Label, 40)
		st.Value = statValue(d, *st, time.Now())
	}
	if len(spec.Actions) > maxViewActions {
		spec.Actions = spec.Actions[:maxViewActions]
	}
	for i, a := range spec.Actions {
		spec.Actions[i] = truncate(strings.TrimSpace(a), 120)
	}
	// A view with no columns shows the title, the id and the first few fields.
	if len(spec.Columns) == 0 && (spec.View == "list" || spec.View == "table" || spec.View == "timeline" || spec.View == "detail") {
		for _, f := range d.Fields {
			if len(spec.Columns) >= 6 {
				break
			}
			spec.Columns = append(spec.Columns, viewColumn{Field: f.Name})
			used[f.Name] = true
		}
	}
	autoLink(d, &spec, used)
	shown := shownView{viewSpec: spec, Source: d.Tool, Total: d.Total}
	for _, f := range d.Fields {
		if used[f.Name] {
			shown.Fields = append(shown.Fields, f)
		}
	}
	if spec.View != "stats" {
		limit := maxViewRows
		if spec.View == "detail" {
			limit = 1
		}
		for _, r := range d.Rows {
			if len(shown.Rows) >= limit {
				break
			}
			row := map[string]any{}
			for k := range used {
				if v, ok := r[k]; ok {
					if s, ok := v.(string); ok {
						v, _ = hideSecrets(s)
					}
					row[k] = v
				}
			}
			shown.Rows = append(shown.Rows, row)
		}
	}
	return shown, nil
}

// checkViewLink accepts a url field or an https template whose {names} are fields. No user part, no other scheme.
func checkViewLink(d *dataset, link string, used map[string]bool) error {
	if f, ok := d.field(link); ok {
		if f.Kind != kindURL {
			return fmt.Errorf("field %q is not a url", link)
		}
		used[link] = true
		return nil
	}
	if len(link) > 300 {
		return errors.New("too long")
	}
	probe := templateVar.ReplaceAllString(link, "x")
	u, err := url.Parse(probe)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || strings.ContainsAny(u.Host, "{}") {
		return fmt.Errorf("%q is not an https address", link)
	}
	for _, m := range templateVar.FindAllStringSubmatch(link, -1) {
		if _, ok := d.field(m[1]); !ok {
			return fmt.Errorf("unknown field %q", m[1])
		}
		used[m[1]] = true
	}
	if i := strings.Index(link, "{"); i >= 0 && i < len("https://")+len(u.Host) {
		return errors.New("a field may not choose the host")
	}
	return nil
}

func numberOf(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}

func matches(r map[string]any, w *viewWhere, now time.Time) bool {
	if w == nil {
		return true
	}
	v, ok := r[w.Field]
	if !ok {
		return false
	}
	if len(w.In) > 0 {
		s := fmt.Sprint(v)
		hit := false
		for _, x := range w.In {
			if strings.EqualFold(x, s) {
				hit = true
			}
		}
		if !hit {
			return false
		}
	}
	if w.OlderThanDays > 0 {
		s, _ := v.(string)
		t, ok := parseDate(s)
		if !ok || now.Sub(t) <= time.Duration(w.OlderThanDays)*24*time.Hour {
			return false
		}
	}
	return true
}

// statValue works a stat out over all the rows the server kept.
func statValue(d *dataset, st viewStat, now time.Time) float64 {
	var vals []float64
	count := 0
	for _, r := range d.Rows {
		if !matches(r, st.Where, now) {
			continue
		}
		count++
		if f, ok := numberOf(r[st.Field]); ok {
			vals = append(vals, f)
		}
	}
	switch st.Op {
	case "", "count":
		if st.Where == nil && d.Total > count {
			return float64(d.Total) // every row counts, the ones past the cap too
		}
		return float64(count)
	case "sum", "avg":
		sum := 0.0
		for _, v := range vals {
			sum += v
		}
		if st.Op == "avg" && len(vals) > 0 {
			return math.Round(sum/float64(len(vals))*100) / 100
		}
		return math.Round(sum*100) / 100
	case "min", "max":
		if len(vals) == 0 {
			return 0
		}
		m := vals[0]
		for _, v := range vals {
			if (st.Op == "min" && v < m) || (st.Op == "max" && v > m) {
				m = v
			}
		}
		return m
	}
	return 0
}

// viewGuidance tells the model how to answer with a view. It is given only where views are drawn: a chat with a book.
func viewGuidance(ctx context.Context) string {
	if viewBookFrom(ctx) == nil {
		return ""
	}
	return `

Showing data as a view: when a tool result is kept as a dataset (the result ends with "[Forgeline kept this result as dataset ds_N ...]") and the answer is about several records (tickets, pull requests, resources, costs, alarms, runs) or one record with many fields, show it as a view instead of listing the rows: write one sentence or two that answer the question, then a block like this (JSON, only these keys):
` + viewFence + `
{"view":"list","data":"ds_1","title":"Your open tickets","columns":[{"field":"priority","as":"badge"},{"field":"key","as":"id","link":"https://example.atlassian.net/browse/{key}"},{"field":"summary","as":"title"},{"field":"status","as":"chip"},{"field":"updated","as":"age"}],"groupBy":["status","priority"],"sort":{"field":"updated","desc":true},"dim":{"field":"updated","olderThanDays":90},"stats":[{"label":"Open"},{"label":"Critical or major","where":{"field":"priority","in":["Critical","Major"]}},{"label":"Idle over 90 days","where":{"field":"updated","olderThanDays":90}}],"actions":["Plan my week from these"]}
` + "```" + `
- view: list (records with badges, grouped), table (columns to compare), stats (only the numbers), chart (needs "chart":{"x":"label field","y":"number field","as":"money"}; no y counts rows), timeline (needs "time":"date field"), detail (one record).
- Use only field names the dataset lists. columns[].as: title, id, badge (priority, severity), chip (status), age (how long ago), date, number, money, link, text. A link is a url field or an https template with {field}; the host must be written out, never taken from a field.
- stats: op count (default), sum, avg, min or max of a number field; where filters by "in" values or "olderThanDays". The server works the numbers out; never write them yourself.
- actions: up to four short next steps the person may want; a button sends its words as their next message.
- Link the id column to the record's page: a url field such as link (Jira results have one), html_url or webUrl. Without a link the server links the id column to such a field itself.
- The server sends the rows; never copy rows into your text. At most four views in one answer. For one or two values, plain text is better than a view.`
}

var jiraSelf = regexp.MustCompile(`^https://([A-Za-z0-9.\-]+)/rest/api/\d+/issue/\d+$`)
var jiraKey = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,14}-\d+$`)

// addBrowseLinks gives Jira issues a "link" field: their API address ("self") names the site, and the key the issue, so
// https://<site>/browse/<key> is the page a person opens. Other results are left as they are.
func addBrowseLinks(d *dataset) {
	if _, ok := d.field("link"); ok {
		return
	}
	added := false
	for _, r := range d.Rows {
		self, _ := r["self"].(string)
		key, _ := r["key"].(string)
		if m := jiraSelf.FindStringSubmatch(self); m != nil && jiraKey.MatchString(key) {
			r["link"] = "https://" + m[1] + "/browse/" + key
			added = true
		}
	}
	if added {
		d.Fields = append(d.Fields, dataField{Name: "link"})
	}
}

// webLinkNames are the url fields that open a page for a person, best first; an API address ("self", "url" on GitHub) is not.
var webLinkNames = []string{"link", "html_url", "webUrl", "web_url", "browseUrl", "permalink", "url"}

// autoLink links the view's id column (or else its title column) to the record's page when the model gave no link at all.
func autoLink(d *dataset, spec *viewSpec, used map[string]bool) {
	target := -1
	for i, c := range spec.Columns {
		if c.Link != "" || c.As == "link" {
			return
		}
		f, _ := d.field(c.Field)
		if target < 0 && (c.As == "id" || (c.As == "" && f.Kind == kindID)) {
			target = i
		}
	}
	if target < 0 {
		for i, c := range spec.Columns {
			f, _ := d.field(c.Field)
			if c.As == "title" || (c.As == "" && f.Kind == kindTitle) {
				target = i
				break
			}
		}
	}
	if target < 0 {
		return
	}
	for _, name := range webLinkNames {
		if f, ok := d.field(name); ok && f.Kind == kindURL && !(name == "url" && strings.Contains(firstString(d, name), "api.github.com")) {
			spec.Columns[target].Link = name
			used[name] = true
			return
		}
	}
}

func firstString(d *dataset, field string) string {
	for _, r := range d.Rows {
		if s, ok := r[field].(string); ok {
			return s
		}
	}
	return ""
}
