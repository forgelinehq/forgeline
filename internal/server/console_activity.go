package server

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/forgelinehq/forgeline/internal/docstore"
)

// My activity (design note 062, slice 6): what the signed-in person did and what the assistant did as them, newest first.
//
// It is read from the audit log and is only ever the asker's own events: the filter is the asker's name and cannot be
// changed by a parameter. It leaves out the address the request came from. Administrators read everyone's in the audit
// log. Nothing here changes anything: there is no Undo yet, because an action is only reversible where a reverse exists
// for it, and none has been built.
type activityEvent struct {
	ID      string    `json:"id"`
	Time    time.Time `json:"time"`
	Action  string    `json:"action"`
	Target  string    `json:"target,omitempty"`
	Detail  string    `json:"detail,omitempty"`
	Allowed bool      `json:"allowed"`
}

func (s *Server) handleMyActivity(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	if p.UserID == "" {
		writeError(w, http.StatusForbidden, "the shared token has no person whose activity this could be")
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &limit); err != nil || limit < 1 || limit > 200 {
			writeError(w, http.StatusBadRequest, "limit must be 1 to 200")
			return
		}
	}
	before := r.URL.Query().Get("before")
	if before != "" && !auditCursorRE.MatchString(before) {
		writeError(w, http.StatusBadRequest, "before is an event id, as returned in next")
		return
	}
	docs, err := s.docs.List(r.Context(), kindAudit, docstore.ListOptions{Desc: true, Limit: auditScanWindow, Before: before})
	if err != nil {
		s.internalError(w, "reading the audit log", err)
		return
	}
	events, err := docstore.Decode[AuditEvent](docs)
	if err != nil {
		s.internalError(w, "reading the audit log", err)
		return
	}
	out, next := []activityEvent{}, ""
	for _, e := range events {
		if !strings.EqualFold(e.Actor, p.Name) {
			continue
		}
		out = append(out, activityEvent{ID: e.ID, Time: e.Time, Action: e.Action, Target: e.Target, Detail: e.Detail, Allowed: e.Allowed})
		if len(out) == limit {
			next = e.ID
			break
		}
	}
	if next == "" && len(docs) == auditScanWindow && len(events) > 0 {
		next = events[len(events)-1].ID // the window ended before the page filled: keep looking further back
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": out, "next": next})
}
