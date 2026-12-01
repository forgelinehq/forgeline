package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// A run of the assistant belongs to the server, not to the browser that started it. Its events are kept as they are
// made, so the page can go away (a reload, a closed tab, a lost connection) and come back to the same answer, still
// working or finished. Stopping is something the person asks for; leaving is not.

const (
	feedKeep      = 2 * time.Minute // how long a finished run's events stay, so a reload just after it ended still sees it
	feedMaxBytes  = 24 << 20        // a run that makes more than this keeps only its ending
	feedQuestionN = 300
)

type runFeed struct {
	mu        sync.Mutex
	owner     string // the person's name
	conv      string
	question  string
	started   time.Time
	events    [][]byte
	size      int
	truncated bool
	done      bool
	wake      chan struct{}
	cancel    context.CancelFunc
}

// send adds one event, in the form the console reads (an AG-UI event as a server-sent event).
func (f *runFeed) send(typ string, fields map[string]any) {
	if fields == nil {
		fields = map[string]any{}
	}
	fields["type"] = typ
	fields["timestamp"] = time.Now().UnixMilli()
	b, _ := json.Marshal(fields)
	line := []byte(fmt.Sprintf("data: %s\n\n", b))
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.done {
		return
	}
	if f.size+len(line) > feedMaxBytes && typ != "RUN_FINISHED" && typ != "RUN_ERROR" {
		f.truncated = true
		return
	}
	f.events = append(f.events, line)
	f.size += len(line)
	close(f.wake)
	f.wake = make(chan struct{})
}

func (f *runFeed) finish() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.done {
		f.done = true
		close(f.wake)
	}
}

func (f *runFeed) running() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.done
}

// follow writes the events from the first one, then each new one, until the run ends or the viewer leaves. A viewer
// leaving does nothing to the run.
func (f *runFeed) follow(ctx context.Context, w http.ResponseWriter) {
	rc := http.NewResponseController(w)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no") // ask reverse proxies not to buffer the stream
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()
	t := time.NewTicker(keepAliveEvery)
	defer t.Stop()
	from := 0
	for {
		f.mu.Lock()
		pending, done, wake := f.events[from:], f.done, f.wake
		f.mu.Unlock()
		for _, e := range pending {
			if _, err := w.Write(e); err != nil {
				return
			}
		}
		from += len(pending)
		if len(pending) > 0 {
			_ = rc.Flush()
			continue
		}
		if done {
			return
		}
		select {
		case <-wake:
		case <-t.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return
			}
			_ = rc.Flush()
		case <-ctx.Done():
			return
		}
	}
}

// feedBook is the runs of the assistant that are working or have only just ended, by person and conversation.
type feedBook struct {
	mu sync.Mutex
	m  map[string]*runFeed
}

func feedKey(owner, conv string) string { return owner + "\x00" + conv }

// start opens the feed of a new run, or says that the conversation is still working on the last one.
func (b *feedBook) start(owner, conv, question string, cancel context.CancelFunc) (*runFeed, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.m == nil {
		b.m = map[string]*runFeed{}
	}
	if old := b.m[feedKey(owner, conv)]; old != nil && old.running() {
		return nil, false
	}
	f := &runFeed{owner: owner, conv: conv, question: truncate(question, feedQuestionN), started: time.Now(), wake: make(chan struct{}), cancel: cancel}
	b.m[feedKey(owner, conv)] = f
	return f, true
}

func (b *feedBook) get(owner, conv string) *runFeed {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.m[feedKey(owner, conv)]
}

// runningCount is how many runs are working now, whoever started them.
func (b *feedBook) runningCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := 0
	for _, f := range b.m {
		if f.running() {
			n++
		}
	}
	return n
}

// retire forgets a finished run after a while.
func (b *feedBook) retire(f *runFeed) {
	time.AfterFunc(feedKeep, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.m[feedKey(f.owner, f.conv)] == f {
			delete(b.m, feedKey(f.owner, f.conv))
		}
	})
}

// activeFor lists the person's runs that are still working.
func (b *feedBook) activeFor(owner string) []map[string]any {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := []map[string]any{}
	for _, f := range b.m {
		if f.owner == owner && f.running() {
			out = append(out, map[string]any{"conversation": f.conv, "question": f.question, "started": f.started})
		}
	}
	return out
}

// handleAssistantRunStream joins a run that is already working: it replays what happened and follows what comes.
func (s *Server) handleAssistantRunStream(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	f := s.feeds.get(p.Name, r.PathValue("conv"))
	if f == nil {
		writeError(w, http.StatusNotFound, "no run of yours is working on that conversation")
		return
	}
	f.follow(r.Context(), w)
}

// handleAssistantRunStop is the person asking the assistant to stop. Closing the page is not that.
func (s *Server) handleAssistantRunStop(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r.Context())
	f := s.feeds.get(p.Name, r.PathValue("conv"))
	if f == nil || !f.running() {
		writeError(w, http.StatusNotFound, "no run of yours is working on that conversation")
		return
	}
	f.cancel()
	s.auditReq(r, "assistant.run.stop", "assistant", "stopped by the person", true)
	writeJSON(w, http.StatusOK, map[string]bool{"stopped": true})
}

// handleAssistantRunsActive says which of the person's runs are still working, so a page that was reloaded can join them.
func (s *Server) handleAssistantRunsActive(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"runs": s.feeds.activeFor(principalFrom(r.Context()).Name)})
}
