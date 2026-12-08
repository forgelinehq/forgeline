package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// The graph of what the assistant has learned (design note 064). It is derived on every request from the notes and
// files a person may read, so it shows nothing they could not already see and stores nothing of its own.

// MemItemRef names one note or file in the graph.
type MemItemRef struct {
	Kind  string `json:"kind"` // note or file
	ID    string `json:"id"`
	Label string `json:"label"` // a file's path, or the start of a note
	About string `json:"about"` // me or system for a note, me or org for a file
}

// MemEntityJSON is a name the memory knows and everything that mentions it.
type MemEntityJSON struct {
	Name  string       `json:"name"`
	Items []MemItemRef `json:"items"`
}

// MemGraphJSON is what the Memory page shows under "What it has learned".
type MemGraphJSON struct {
	Enabled  bool            `json:"enabled"`
	Entities []MemEntityJSON `json:"entities"`
	Similar  [][2]MemItemRef `json:"similar"` // pairs that say nearly the same: candidates to merge
	Items    int             `json:"items"`
}

const (
	maxGraphEntities = 100
	maxSimilarPairs  = 20
	similarJaccard   = 0.7
)

// memItems are the notes and files that may inform this person's prompt: current, confirmed, and theirs or shared.
func (s *Server) memItems(ctx context.Context, p Principal, now time.Time) ([]memDoc, map[string]MemItemRef, map[string]string) {
	var docs []memDoc
	refs := map[string]MemItemRef{}
	text := map[string]string{}
	if all, err := s.allNotes(ctx); err == nil {
		for _, n := range all {
			if n.Status == memActive && (n.About == aboutSystem || n.About == aboutMe && n.Owner == p.UserID && p.UserID != "") {
				id := "n:" + n.ID
				docs = append(docs, memDoc{ID: id, Text: n.Text, Boost: noteBoost(n, now)})
				refs[id] = MemItemRef{Kind: "note", ID: n.ID, Label: truncate(n.Text, 80), About: n.About}
				text[id] = n.Text
			}
		}
	}
	if all, err := s.allMemFiles(ctx); err == nil {
		for _, f := range currentMemFiles(visibleMemFiles(all, p), now) {
			if !f.Pending {
				id := "f:" + f.ID
				docs = append(docs, memDoc{ID: id, Text: f.Path + "\n" + f.Content, Names: f.Content, Boost: fileBoost(f, now)})
				refs[id] = MemItemRef{Kind: "file", ID: f.ID, Label: f.Path, About: f.Scope}
				text[id] = f.Content
			}
		}
	}
	sort.SliceStable(docs, func(i, j int) bool { return docs[i].ID < docs[j].ID })
	return docs, refs, text
}

func (s *Server) handleMemoryGraph(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	out := MemGraphJSON{Enabled: s.memoryOn(r.Context()), Entities: []MemEntityJSON{}, Similar: [][2]MemItemRef{}}
	if !out.Enabled {
		writeJSON(w, http.StatusOK, out)
		return
	}
	docs, refs, _ := s.memItems(r.Context(), p, time.Now().UTC())
	out.Items = len(docs)
	g := buildMemGraph(docs)
	for name, ids := range g.byEntity {
		e := MemEntityJSON{Name: name}
		for _, id := range ids {
			e.Items = append(e.Items, refs[id])
		}
		out.Entities = append(out.Entities, e)
	}
	sort.Slice(out.Entities, func(i, j int) bool {
		a, b := out.Entities[i], out.Entities[j]
		if len(a.Items) != len(b.Items) {
			return len(a.Items) > len(b.Items)
		}
		return a.Name < b.Name
	})
	if len(out.Entities) > maxGraphEntities {
		out.Entities = out.Entities[:maxGraphEntities]
	}
	sets := make([]map[string]bool, len(docs))
	for i, d := range docs {
		sets[i] = termSet(d.Text)
	}
	for i := range docs {
		for j := i + 1; j < len(docs) && len(out.Similar) < maxSimilarPairs; j++ {
			if refs[docs[i].ID].Kind == refs[docs[j].ID].Kind && jaccard(sets[i], sets[j]) >= similarJaccard {
				out.Similar = append(out.Similar, [2]MemItemRef{refs[docs[i].ID], refs[docs[j].ID]})
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// memRelated is the assistant's `related` command: what shares a name with a file or with the best matches for a query.
func (s *Server) memRelated(ctx context.Context, p Principal, a memArgs, vis []MemFile) (string, error) {
	now := time.Now().UTC()
	docs, refs, text := s.memItems(ctx, p, now)
	var seeds []string
	switch {
	case strings.TrimSpace(a.Path) != "":
		path := strings.TrimRight(strings.TrimSpace(a.Path), "/")
		for _, f := range vis {
			if f.Path == path {
				seeds = []string{"f:" + f.ID}
			}
		}
		if len(seeds) == 0 {
			return "", fmt.Errorf("the file %s does not exist, or no longer holds", path)
		}
	case strings.TrimSpace(a.Query) != "":
		for _, r := range hybridRank(docs, a.Query) {
			if r.Relevant && len(seeds) < 3 {
				seeds = append(seeds, r.ID)
			}
		}
	default:
		return "", errors.New("related needs a path or a query")
	}
	if len(seeds) == 0 {
		return "Nothing in memory matches that.", nil
	}
	g := buildMemGraph(docs)
	var b strings.Builder
	for _, c := range g.expand(seeds, 8) {
		ref := refs[c.ID]
		label := ref.Label
		if ref.Kind == "file" {
			label += ": " + fileGist(text[c.ID])
		} else {
			label = "(note) " + label
		}
		fmt.Fprintf(&b, "%s [shares %d name(s) with %s]\n", label, c.Shared, refs[c.Via].Label)
	}
	if b.Len() == 0 {
		return "Nothing else in memory shares a name with that.", nil
	}
	return b.String(), nil
}
