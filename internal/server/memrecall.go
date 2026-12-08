package server

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Recall for assistant memory (design note 064): finding what it knows and connecting what it has learned. Everything
// here is a pure function of the text it is given: no model call, no stored index, no new dependency. The graph is
// derived on every read from items that already passed the memory rules, so it can hold nothing they did not.

const (
	rrfK             = 60    // reciprocal rank fusion: how fast a lower rank counts for less
	boostWeight      = 0.008 // how much use and recency can move an item that matched (a match is worth about 0.03)
	graphDecay       = 0.4   // a connected item scores this fraction of the item that led to it
	fuzzyRelevant    = 0.5   // the share of the question's letter groups an item must hold to count as a fuzzy match
	maxEntities      = 20    // names taken from one item
	duplicateJaccard = 0.85  // two items whose terms overlap this much say the same thing
)

// --- terms ---

var plainStop = map[string]bool{
	"the": true, "and": true, "for": true, "that": true, "with": true, "this": true, "are": true, "was": true, "you": true,
	"our": true, "what": true, "how": true, "can": true, "from": true, "have": true, "not": true, "but": true, "all": true,
	"does": true, "did": true, "who": true, "why": true, "when": true, "where": true, "which": true, "your": true, "its": true,
	"has": true, "had": true, "any": true, "please": true, "about": true, "into": true, "there": true, "their": true,
}

// stem trims the endings that make "deploying", "deployed" and "deploys" three words. It is not a linguist's stemmer: it
// only has to turn both sides of a comparison into the same thing.
func stem(w string) string {
	n := len(w)
	switch {
	case n > 4 && strings.HasSuffix(w, "ies"):
		w = w[:n-3] + "y"
	case n > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && !strings.HasSuffix(w, "us") && !strings.HasSuffix(w, "is"):
		w = w[:n-1]
	}
	n = len(w)
	switch {
	case n > 5 && strings.HasSuffix(w, "ing"):
		w = w[:n-3]
	case n > 4 && strings.HasSuffix(w, "ed"):
		w = w[:n-2]
	}
	n = len(w)
	if n > 4 && w[n-1] == w[n-2] && !strings.ContainsRune("lsz", rune(w[n-1])) { // "runn" -> "run"
		w = w[:n-1]
	}
	if n = len(w); n > 4 && strings.HasSuffix(w, "e") { // "service" and "services" meet at "servic"
		w = w[:n-1]
	}
	return w
}

func splitWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
	})
}

// terms are the stems of the words worth matching in a text. A name such as ap-south-1 gives its parts and itself, so
// a question may use either. A token with a digit is kept however short ("1", "ec2"): "Run 1" is not "Run 2".
func terms(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) {
		parts := splitWords(f)
		if len(parts) > 1 {
			out = append(out, strings.Trim(f, "-_"))
		}
		for _, p := range parts {
			if plainStop[p] {
				continue
			}
			if strings.ContainsAny(p, "0123456789") || len(p) >= 3 {
				out = append(out, stem(p))
			}
		}
	}
	return out
}

func termSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, t := range terms(s) {
		out[t] = true
	}
	return out
}

func jaccard(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	in := 0
	for t := range a {
		if b[t] {
			in++
		}
	}
	return float64(in) / float64(len(a)+len(b)-in)
}

// gramSet is the three-letter groups of each word of a text, so "clustr" shares most of its groups with "cluster".
func gramSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range splitWords(s) {
		if plainStop[w] || len(w) < 3 && !strings.ContainsAny(w, "0123456789") {
			continue
		}
		p := []rune(" " + w + " ")
		for i := 0; i+3 <= len(p); i++ {
			out[string(p[i:i+3])] = true
		}
	}
	return out
}

// --- ranking ---

// memDoc is one thing that can be remembered: a note or a file. Boost is 0 to 1 and says how useful and recent it has
// been; it only breaks ties between things that match and lifts the ones that do not.
type memDoc struct {
	ID    string
	Text  string // what is searched: for a file, its path and its content
	Names string // what names are taken from, when that is less than Text: a file's path is not a name it learned
	Boost float64
}

type memScore struct {
	ID       string
	Score    float64
	Lex      float64 // BM25 on stems
	Fuzzy    float64 // the share of the question's letter groups the item holds, weighted by how rare they are
	Via      string  // for an item that matched nothing itself: the item it is connected to
	Relevant bool    // matched the question by words or by letter groups
}

// hybridRank orders docs for a question. Two rankings, by words and by letter groups, are fused by rank so neither
// score has to be tuned against the other, and use and recency move the result a little.
func hybridRank(docs []memDoc, question string) []memScore {
	out := make([]memScore, len(docs))
	if len(docs) == 0 {
		return out
	}
	q := terms(question)
	qGrams := gramSet(question)
	tfs := make([]map[string]int, len(docs))
	lens := make([]int, len(docs))
	df := map[string]int{}
	grams := make([]map[string]bool, len(docs))
	gdf := map[string]int{}
	total := 0
	for i, d := range docs {
		tf := map[string]int{}
		for _, w := range terms(d.Text) {
			tf[w]++
			lens[i]++
		}
		for w := range tf {
			df[w]++
		}
		tfs[i] = tf
		total += lens[i]
		grams[i] = gramSet(d.Text)
		for g := range grams[i] {
			gdf[g]++
		}
	}
	avg := math.Max(float64(total)/float64(len(docs)), 1)
	n := float64(len(docs))
	var qWeight float64
	for g := range qGrams {
		qWeight += math.Log(1 + n/float64(1+gdf[g]))
	}
	for i, d := range docs {
		out[i] = memScore{ID: d.ID}
		for _, w := range q {
			if df[w] == 0 {
				continue
			}
			idf := math.Log(1 + (n-float64(df[w])+0.5)/(float64(df[w])+0.5))
			tf := float64(tfs[i][w])
			out[i].Lex += idf * tf * 2.2 / (tf + 1.2*(0.25+0.75*float64(lens[i])/avg))
		}
		if qWeight > 0 {
			var have float64
			for g := range qGrams {
				if grams[i][g] {
					have += math.Log(1 + n/float64(1+gdf[g]))
				}
			}
			out[i].Fuzzy = have / qWeight
		}
		out[i].Relevant = out[i].Lex > 0 || out[i].Fuzzy >= fuzzyRelevant
	}
	rrf := make([]float64, len(docs))
	fuse := func(less func(a, b int) bool, keep func(i int) bool) {
		idx := make([]int, 0, len(docs))
		for i := range docs {
			if keep(i) {
				idx = append(idx, i)
			}
		}
		sort.SliceStable(idx, func(a, b int) bool { return less(idx[a], idx[b]) })
		for rank, i := range idx {
			rrf[i] += 1 / float64(rrfK+rank+1)
		}
	}
	fuse(func(a, b int) bool { return out[a].Lex > out[b].Lex }, func(i int) bool { return out[i].Lex > 0 })
	fuse(func(a, b int) bool { return out[a].Fuzzy > out[b].Fuzzy }, func(i int) bool { return out[i].Fuzzy >= fuzzyRelevant/2 })
	for i, d := range docs {
		out[i].Score = rrf[i] + boostWeight*math.Min(math.Max(d.Boost, 0), 1)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

// --- names and the graph ---

var (
	linkRE   = regexp.MustCompile(`\[\[([^\[\]\n]{1,64})\]\]`)
	nameRE   = regexp.MustCompile(`[A-Za-z0-9](?:[A-Za-z0-9._-]*[A-Za-z0-9])?`)
	capsStop = map[string]bool{"THE": true, "AND": true, "NOT": true, "FOR": true, "TODO": true, "NOTE": true, "NOTES": true, "THIS": true, "WITH": true}
)

func hasDigit(s string) bool  { return strings.ContainsAny(s, "0123456789") }
func hasLetter(s string) bool { return strings.IndexFunc(s, unicode.IsLetter) >= 0 }

func camelCase(s string) bool {
	r := []rune(s)
	for i := 1; i < len(r); i++ {
		if unicode.IsLower(r[i-1]) && unicode.IsUpper(r[i]) {
			return true
		}
	}
	return false
}

// entitiesOf are the names a text mentions, lower-cased and without repeats: what it links with [[double brackets]],
// identifiers (Dev01, ap-south-1, snap_app), CamelCase, ALL-CAPS words, and capitalised words that do not start a
// sentence (Mumbai). Plain words are not names.
func entitiesOf(text string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(e string) {
		e = strings.ToLower(strings.Trim(strings.TrimSpace(e), ".-_"))
		if len(e) < 2 || seen[e] || len(out) >= maxEntities {
			return
		}
		seen[e] = true
		out = append(out, e)
	}
	for _, m := range linkRE.FindAllStringSubmatch(text, -1) {
		add(m[1])
	}
	text = linkRE.ReplaceAllString(text, " ")
	for _, loc := range nameRE.FindAllStringIndex(text, -1) {
		w := text[loc[0]:loc[1]]
		start := true // the first word of a sentence, a line or a list item is capitalised for no reason
		for i := loc[0] - 1; i >= 0; i-- {
			c := text[i]
			if c == ' ' || c == '\t' {
				continue
			}
			start = strings.IndexByte(".!?:\n#-*>|", c) >= 0
			break
		}
		letters := strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) {
				return r
			}
			return -1
		}, w)
		switch {
		case hasDigit(w) && hasLetter(w): // dev01, ec2, ap-south-1
			add(w)
		case strings.ContainsAny(w, "-_") && len(w) >= 5 && hasLetter(w) && !plainStop[strings.ToLower(w)]: // snap-app
			add(w)
		case camelCase(w):
			add(w)
		case len(letters) >= 3 && w == strings.ToUpper(w) && !capsStop[w]:
			add(w)
		case !start && len(w) >= 3 && unicode.IsUpper([]rune(w)[0]) && !plainStop[strings.ToLower(w)]:
			add(w)
		}
	}
	return out
}

// memGraph connects items through the names they share.
type memGraph struct {
	byItem   map[string][]string // item -> names
	byEntity map[string][]string // name -> items, in the order they were given
	order    []string
}

func buildMemGraph(docs []memDoc) *memGraph {
	g := &memGraph{byItem: map[string][]string{}, byEntity: map[string][]string{}}
	for _, d := range docs {
		src := d.Names
		if src == "" {
			src = d.Text
		}
		es := entitiesOf(src)
		g.byItem[d.ID] = es
		g.order = append(g.order, d.ID)
		for _, e := range es {
			g.byEntity[e] = append(g.byEntity[e], d.ID)
		}
	}
	return g
}

// expand is the items that share a name with any of seeds, the ones sharing most first, and not the seeds themselves.
func (g *memGraph) expand(seeds []string, limit int) []connected {
	isSeed := map[string]bool{}
	for _, s := range seeds {
		isSeed[s] = true
	}
	shared := map[string]int{}
	via := map[string]string{}
	for _, s := range seeds {
		for _, e := range g.byItem[s] {
			if len(g.byEntity[e]) > 12 { // a name in most items connects nothing
				continue
			}
			for _, o := range g.byEntity[e] {
				if !isSeed[o] {
					shared[o]++
					if via[o] == "" {
						via[o] = s
					}
				}
			}
		}
	}
	var out []connected
	for id, n := range shared {
		out = append(out, connected{ID: id, Shared: n, Via: via[id]})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Shared != out[j].Shared {
			return out[i].Shared > out[j].Shared
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

type connected struct {
	ID     string
	Shared int
	Via    string
}

// rankWithGraph is hybridRank followed by one step along the graph: an item that shares a name with one of the best
// matches, and matched nothing itself, joins the ranking below them.
func rankWithGraph(docs []memDoc, question string) []memScore {
	ranked := hybridRank(docs, question)
	var seeds []string
	score := map[string]float64{}
	for _, r := range ranked {
		score[r.ID] = r.Score
		if r.Relevant && len(seeds) < 3 {
			seeds = append(seeds, r.ID)
		}
	}
	if len(seeds) == 0 {
		return ranked
	}
	rel := map[string]bool{}
	for _, r := range ranked {
		rel[r.ID] = r.Relevant
	}
	extra := map[string]connected{}
	for _, c := range buildMemGraph(docs).expand(seeds, 6) {
		if !rel[c.ID] {
			extra[c.ID] = c
		}
	}
	for i := range ranked {
		if c, ok := extra[ranked[i].ID]; ok {
			ranked[i].Via = c.Via
			ranked[i].Score += graphDecay * score[c.Via]
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].Score > ranked[j].Score })
	return ranked
}

// excerpt is the lines of a text that mention the question's terms, or its first lines, in at most limit bytes.
func excerpt(text, question string, limit int) string {
	want := termSet(question)
	var picked, rest []string
	for _, l := range strings.Split(text, "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		hit := false
		for _, t := range terms(l) {
			if want[t] {
				hit = true
				break
			}
		}
		if hit {
			picked = append(picked, l)
		} else {
			rest = append(rest, l)
		}
	}
	var b strings.Builder
	for _, l := range append(picked, rest...) {
		if b.Len()+len(l)+3 > limit {
			if b.Len() == 0 {
				b.WriteString(truncate(l, limit-3) + "\n")
			}
			break
		}
		b.WriteString("  " + l + "\n")
	}
	return b.String()
}
