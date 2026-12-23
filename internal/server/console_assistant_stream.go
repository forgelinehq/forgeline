package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// The assistant as an event stream (design note 024). POST /v1/assistant/runs takes the same body as
// /v1/assistant/chat and answers with server-sent events that follow the AG-UI vocabulary
// (RUN_STARTED, TOOL_CALL_*, TEXT_MESSAGE_*, CUSTOM, RUN_FINISHED, RUN_ERROR). It runs the same
// lookup loop with the same checks, limits and audit entries; it only shows the steps as they
// happen. What the assistant may do is unchanged. The backends return a whole answer, so the answer
// arrives as one TEXT_MESSAGE_CONTENT, not word by word.

const previewMax = 2048 // bytes of a lookup result shown in a step card
const argsMax = 400     // bytes of a lookup's arguments shown in a step card

const (
	evToolStart  = "tool_start"
	evToolResult = "tool_result"
	evPlan       = "plan"  // Content is the plan as JSON (note 052)
	evFlush      = "flush" // send the cards, proposals and notes waiting in the sink now, outside a tool call
	evText       = "text"  // Content is the next piece of the answer, as the agent writes it (note 053)
)

// assistEvent is a step of the lookup loop, reported to whoever is watching it.
type assistEvent struct {
	Kind    string
	ID      string // identifies one lookup across its start and its result
	Tool    string
	Args    string // a short, readable form of the arguments
	Content string // the result, cut, or the reason it was refused
	OK      bool
}

type assistObserverKey struct{}
type assistObserver func(assistEvent)

// lookupObserver is the watcher the request carries, or nil.
func lookupObserver(ctx context.Context) assistObserver {
	f, _ := ctx.Value(assistObserverKey{}).(assistObserver)
	return f
}

// argsPreview is what a step card shows of a lookup's arguments. A call_aws command is shown the way
// the audit log records it; other arguments are shown as the compact JSON the model wrote, cut.
func argsPreview(c lookupCall) string {
	if c.Tool == "call_aws" {
		return truncate(lookupDetail(c), argsMax)
	}
	var buf strings.Builder
	var v any
	if json.Unmarshal(c.Args, &v) == nil {
		if b, err := json.Marshal(v); err == nil {
			buf.Write(b)
		}
	}
	if buf.String() == "{}" || buf.Len() == 0 {
		return ""
	}
	return truncate(buf.String(), argsMax)
}

func (s *Server) handleAssistantRun(w http.ResponseWriter, r *http.Request) {
	job, ok := s.prepareChat(w, r)
	if !ok {
		return
	}
	if job.autopilot != nil && !s.autopilotAllowed(r.Context()) {
		writeError(w, http.StatusForbidden, "an administrator has turned autopilot off")
		return
	}
	thread := "assistant"
	// A person with an account keeps a history. The conversation id is the one they sent, if it is theirs.
	conv := job.conv
	if job.p.UserID != "" {
		if _, mine := s.getConversation(r.Context(), job.p.UserID, conv); !mine {
			var other Conversation
			if conv == "" || !conversationIDRE.MatchString(conv) || s.docs.Get(r.Context(), kindChat, conv, &other) == nil {
				conv = randomID() // none, malformed, or someone else's: start a new one
			}
		}
		thread = conv
	}
	// The run belongs to the server: the page may go away and come back (a reload, a lost connection) without ending it.
	// Only the server stopping, or the person asking it to stop, does.
	runCtx, cancel := context.WithCancel(withPersonalAllowed(context.WithoutCancel(job.choice)))
	out, started := s.feeds.start(job.p.Name, thread, job.message, cancel)
	if !started {
		cancel()
		writeError(w, http.StatusConflict, "this conversation is still working on your last message: wait for it, or stop it")
		return
	}
	ip := clientIP(r)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer s.feeds.retire(out)
		defer out.finish()
		defer cancel()
		if s.baseCtx != nil {
			stop := context.AfterFunc(s.baseCtx, cancel)
			defer stop()
		}
		s.runAssistant(runCtx, job, thread, conv, ip, out)
	}()
	out.follow(r.Context(), w)
}

// runAssistant does the work of one message and reports it as events on the feed.
func (s *Server) runAssistant(base context.Context, job chatJob, thread, conv, ip string, out *runFeed) {
	audit := func(action, detail string, ok bool) { _ = s.audit(base, job.p, ip, action, "assistant", detail, ok) }
	runID := randomID()
	out.send("RUN_STARTED", map[string]any{"threadId": thread, "runId": runID})

	sink := &lookupSink{}
	var ap *autopilot
	if job.autopilot != nil {
		key := autopilotKeyFor(job.p, thread)
		var started bool
		ap, started = s.startAutopilot(key, *job.autopilot)
		ap.mu.Lock()
		ap.notify = func(v map[string]any) { out.send("CUSTOM", map[string]any{"name": "forgeline.autopilot", "value": v}) }
		ap.mu.Unlock()
		if started {
			audit("assistant.autopilot.start", fmt.Sprintf("%d steps until %s", ap.steps, ap.until.UTC().Format(time.RFC3339)), true)
		}
		ap.tell("on")
		defer func() {
			if why := ap.ended(); why != "" {
				if s.endAutopilot(key) && why != "stopped" {
					audit("assistant.autopilot.end", fmt.Sprintf("ended: %s, %d steps used", why, ap.used), true)
				}
				ap.tell("off")
			}
		}()
	} else {
		s.endAutopilot(autopilotKeyFor(job.p, thread)) // switched off: it does not carry on
	}
	sentP, sentE, sentN, sentA, sentF, sentO := 0, 0, 0, 0, 0, 0
	// flush sends what lookups and cards left in the sink since the last time: proposals, environments, cards, memory files and
	// notes.
	flush := func() {
		// A lookup may have filed a proposal or asked for an environment.
		for ; sentP < len(sink.proposals); sentP++ {
			out.send("CUSTOM", map[string]any{"name": "forgeline.proposal", "value": map[string]any{"id": sink.proposals[sentP]}})
		}
		for ; sentE < len(sink.environments); sentE++ {
			out.send("CUSTOM", map[string]any{"name": "forgeline.environment", "value": map[string]any{"id": sink.environments[sentE]}})
		}
		for ; sentA < len(sink.actions); sentA++ {
			a := sink.actions[sentA]
			out.send("CUSTOM", map[string]any{"name": "forgeline.action", "value": map[string]any{"id": a.ID, "kind": a.Kind, "title": a.Title, "effects": a.Effects, "detail": truncate(a.Detail, cardDetail(a.Kind)), "pipeline": a.Pipeline, "done": a.Result != "" && a.Status == actDone, "result": a.Result, "link": a.Link}})
		}
		for ; sentO < len(sink.offers); sentO++ {
			o := sink.offers[sentO]
			out.send("CUSTOM", map[string]any{"name": "forgeline.file", "value": map[string]any{"path": o.Path, "name": o.Name, "size": o.Size, "title": o.Title}})
		}
		for ; sentF < len(sink.files); sentF++ {
			f := sink.files[sentF]
			out.send("CUSTOM", map[string]any{"name": "forgeline.memory_file", "value": map[string]any{"path": f.Path, "action": f.Action, "pending": f.Pending}})
		}
		for ; sentN < len(sink.notes); sentN++ {
			n := sink.notes[sentN]
			out.send("CUSTOM", map[string]any{"name": "forgeline.memory", "value": map[string]any{"id": n.ID, "text": n.Text, "about": n.About, "status": n.Status}})
		}
	}
	// An agent that writes its answer as it goes streams it: the first piece opens the message, each piece is sent at once, and the
	// end closes it. What was streamed is the answer that is kept, so the history shows what the person saw.
	msgID := randomID()
	var streamed strings.Builder
	streaming := false
	obs := assistObserver(func(ev assistEvent) {
		switch ev.Kind {
		case evText:
			if ev.Content == "" {
				return
			}
			if !streaming {
				streaming = true
				out.send("TEXT_MESSAGE_START", map[string]any{"messageId": msgID, "role": "assistant"})
			}
			streamed.WriteString(ev.Content)
			out.send("TEXT_MESSAGE_CONTENT", map[string]any{"messageId": msgID, "delta": ev.Content})
		case evPlan:
			var items []planItem
			if json.Unmarshal([]byte(ev.Content), &items) == nil {
				out.send("CUSTOM", map[string]any{"name": "forgeline.plan", "value": map[string]any{"items": items}})
			}
		case evToolStart:
			out.send("TOOL_CALL_START", map[string]any{"toolCallId": ev.ID, "toolCallName": ev.Tool})
			out.send("TOOL_CALL_ARGS", map[string]any{"toolCallId": ev.ID, "delta": ev.Args})
			out.send("TOOL_CALL_END", map[string]any{"toolCallId": ev.ID})
		case evToolResult:
			out.send("TOOL_CALL_RESULT", map[string]any{"messageId": ev.ID + "-result", "toolCallId": ev.ID, "role": "tool", "content": ev.Content})
			out.send("CUSTOM", map[string]any{"name": "forgeline.tool_status", "value": map[string]any{"toolCallId": ev.ID, "ok": ev.OK}})
			flush()
		case evFlush:
			flush() // a card prepared outside a tool call, such as the offer to install a missing agent
		}
	})
	ctx := context.WithValue(context.WithValue(base, lookupSinkKey{}, sink), assistObserverKey{}, obs)
	book := &viewBook{} // tool results with records, for the views of this answer (note 065)
	ctx = context.WithValue(ctx, viewBookKey{}, book)
	// What is asked of the person waits on the turn, and their thinking time is not the assistant's.
	turn := newTurn(base)
	defer turn.end()
	ctx = context.WithValue(ctx, turnKey{}, turn)
	if ap != nil {
		ctx = context.WithValue(ctx, autopilotKey{}, ap)
	}
	ctx = context.WithValue(ctx, autopilotConvKey{}, thread) // so autopilot switched on while this runs applies at once
	ctx = context.WithValue(ctx, modeKey{}, newModeState(job.mode, job.autopilot != nil))
	// A person is chatting: the assistant may use and add to memory. The default overview (run ids, pipeline names, counts) is clean; a run, a pipeline or the infrastructure attached as context is text they did not type.
	mt := &memTurn{p: job.p, question: job.message, dirty: job.ctxNote != "overview"}
	ctx = context.WithValue(context.WithValue(ctx, memTurnKey{}, mt), setupKey{}, job.setup)
	// Choose the notes now, so the person can be shown exactly what the assistant was given.
	mt.block, mt.blockDone = s.memoryBlock(ctx, mt), true
	given := job.setup
	if job.ctxText != "" {
		given += "\nThe page (" + job.ctxNote + "):\n" + job.ctxText
	}
	if mt.block != "" {
		given += "\nNotes it was given:\n" + mt.block
	}
	out.send("CUSTOM", map[string]any{"name": "forgeline.context", "value": map[string]any{"note": job.ctxNote, "role": string(job.p.Role), "given": truncate(given, 6<<10)}})
	// A person is present on this stream, so a tool that needs approval can ask them, here, and wait.
	ctx = context.WithValue(ctx, approverKey{}, approver(func(c lookupCall) error {
		defer turn.waiting()()
		return s.askToApprove(turn.ctx, job.p, c, func(id string, wait time.Duration) {
			out.send("CUSTOM", map[string]any{"name": "forgeline.approval", "value": map[string]any{
				"id": id, "tool": c.Tool, "args": argsPreview(c), "integration": integrationOfTool(c.Tool), "expiresInSeconds": int(wait.Seconds())}})
		}, func(id, decision string) {
			out.send("CUSTOM", map[string]any{"name": "forgeline.approval_decided", "value": map[string]any{"id": id, "decision": decision}})
		})
	}))
	// A person is present, so a change the assistant wants to make can be shown to them, here, and wait for their answer.
	ctx = context.WithValue(ctx, permAskerKey{}, permAsker(func(req permRequest) (string, error) {
		defer turn.waiting()()
		return s.askPermission(turn.ctx, job.p, req, func(id string, wait time.Duration) {
			out.send("CUSTOM", map[string]any{"name": "forgeline.permission", "value": map[string]any{
				"id": id, "tool": req.Tool, "command": cutShown(req.Command), "scope": req.Scope, "note": req.Note, "account": req.Account, "why": req.Why, "pattern": req.Pattern, "actions": req.Actions, "expiresInSeconds": int(wait.Seconds())}})
		}, func(id, decision string) {
			out.send("CUSTOM", map[string]any{"name": "forgeline.permission_decided", "value": map[string]any{"id": id, "decision": decision}})
		})
	}))
	// A person is present, so the assistant may stop and ask them a question, here, and wait (note 052).
	// With autopilot on (also when it was switched on during this message) nobody is asked: the assistant chooses.
	ctx = context.WithValue(ctx, askerKey{}, asker(func(q string, options []string) (string, error) {
		qctx := context.WithValue(turn.ctx, autopilotConvKey{}, thread) // the question belongs to this chat
		if liveAutopilot(qctx, job.p) != nil {
			return autopilotChooses, nil
		}
		defer turn.waiting()()
		return s.askPerson(qctx, job.p, q, options, func(id string, wait time.Duration) {
			out.send("CUSTOM", map[string]any{"name": "forgeline.question", "value": map[string]any{"id": id, "question": q, "options": options, "expiresInSeconds": int(wait.Seconds())}})
		}, func(id, answer string) {
			out.send("CUSTOM", map[string]any{"name": "forgeline.question_answered", "value": map[string]any{"id": id, "answer": answer}})
		})
	}))
	var (
		reply   string
		lookups []string
		err     error
	)
	asked := time.Now()
	picked := s.loadAssistant(ctx)
	s.noteHarness(ctx, conv, harnessOf(picked))
	if be := s.loadAssistant(ctx).Backend; be == assistACP {
		reply, err = s.askACP(ctx, job.p, conv, job.message, job.ctxText, s.lookupLines(ctx, job.p.Role), obs)
	} else if be == assistEngine {
		// A real agent harness does the thinking and the doing; Forgeline is its tools, its permission prompt and its log.
		reply, err = s.askEngine(ctx, job.p, conv, job.message, job.ctxText, s.lookupLines(ctx, job.p.Role), obs)
	} else if s.copilotAsAgent(ctx, job.p) {
		// The Copilot CLI as an agent, on the server (note 066). If it cannot start, the text mode answers and says why.
		reply, err = s.askACP(ctx, job.p, conv, job.message, job.ctxText, s.lookupLines(ctx, job.p.Role), obs)
		var down *agentUnavailable
		if errors.As(err, &down) && ctx.Err() == nil { // a person who stopped it does not get a second try
			s.log.Warn("copilot agent mode did not start; using text mode", "err", down.err)
			reply, lookups, err = s.askWithLookups(ctx, job.p, job.turns, job.ctxText, func(tool string, ok bool) {
				audit("assistant.lookup", tool, ok)
			})
			if err == nil {
				reply = "_Copilot's agent mode could not start (" + truncate(down.err.Error(), 160) + "), so this answer used text mode._\n\n" + reply
			}
		}
	} else {
		reply, lookups, err = s.askWithLookups(ctx, job.p, job.turns, job.ctxText, func(tool string, ok bool) {
			audit("assistant.lookup", tool, ok)
		})
	}
	turn.end() // nothing asked during the work can be answered now
	audit("assistant.chat", fmt.Sprintf("%s, %d chars asked, %d lookups, %v, %s %s", job.ctxNote, job.asked, len(lookups), err == nil, harnessOf(picked), picked.Model), err == nil)
	if err != nil {
		if streaming {
			out.send("TEXT_MESSAGE_END", map[string]any{"messageId": msgID}) // close what was already shown
		}
		stopped := errors.Is(err, errRunStopped) || ctx.Err() != nil
		why := "it failed: " + err.Error()
		if stopped {
			why = "stopped by you"
		}
		s.log.Warn("assistant run ended early", "user", job.p.Name, "conversation", conv, "stopped", stopped, "err", err) // so the reason can be found later
		// The turn is kept, with what had been written, so the person can say "continue" and nothing is lost.
		partial := strings.TrimSpace(streamed.String())
		s.saveTurn(base, job.p, conv, job.message, strings.TrimSpace(partial+"\n\n"+interruptedMark+": "+why+".)"), lookups, nil)
		msg := err.Error()
		if stopped {
			msg = "Stopped."
		}
		out.send("RUN_ERROR", map[string]any{"message": msg})
		return
	}
	if streaming {
		reply = strings.TrimSpace(streamed.String())
	}
	s.offerNamedFiles(ctx, job.p, asked, reply, sink)
	flush()
	var refs []chatRef
	for _, id := range sink.proposals {
		refs = append(refs, chatRef{Kind: "proposal", ID: id})
	}
	for _, id := range sink.environments {
		refs = append(refs, chatRef{Kind: "environment", ID: id})
	}
	views := resolveViews(book, reply)
	if len(views) > 0 {
		out.send("CUSTOM", map[string]any{"name": "forgeline.views", "value": map[string]any{"items": views}})
	}
	s.saveTurn(base, job.p, conv, job.message, reply, lookups, refs, views...)
	if !streaming { // nothing was streamed: the answer arrives whole
		out.send("TEXT_MESSAGE_START", map[string]any{"messageId": msgID, "role": "assistant"})
		out.send("TEXT_MESSAGE_CONTENT", map[string]any{"messageId": msgID, "delta": reply})
	}
	out.send("TEXT_MESSAGE_END", map[string]any{"messageId": msgID})
	out.send("RUN_FINISHED", map[string]any{"threadId": thread, "runId": runID, "result": map[string]any{"context": job.ctxNote, "lookups": lookups, "conversation": conv}})
}
