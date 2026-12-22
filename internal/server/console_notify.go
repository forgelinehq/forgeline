package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/forgelinehq/forgeline/internal/authn"
	"github.com/forgelinehq/forgeline/internal/docstore"
)

// Notices tell administrators about changes they need to know of (design note 056, step 3). A notice is written
// before the change it describes runs, so a change that cannot be recorded does not happen; the chat message is sent
// next, and a message that cannot be delivered is kept and shown as undelivered, never dropped.
const (
	kindNotice      = "notice"
	webhookSecret   = "notify.webhook" // internal (has a dot): no pipeline can ask for it
	noticeListLimit = 200
	noticeTimeout   = 8 * time.Second
	maxNoticeText   = 300
)

// Notice kinds and states.
const (
	noticeNotable     = "notable"     // runs, and administrators are told
	noticeDestructive = "destructive" // confirmed by name, and administrators are alerted

	noticePlanned = "planned" // written before the command runs
	noticeDone    = "done"
	noticeFailed  = "failed"
	noticeStopped = "stopped" // the person did not confirm, or it was refused

	deliveryOff         = "off" // no chat webhook is set
	deliverySent        = "sent"
	deliveryUndelivered = "undelivered"
)

// Notice is one thing an administrator should know. It never holds a secret or what a command printed.
type Notice struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	Who      string    `json:"who"`
	Kind     string    `json:"kind"`
	What     string    `json:"what"`              // for example "ec2 TerminateInstances i-0abc"
	Account  string    `json:"account,omitempty"` // the account's name in Forgeline
	Region   string    `json:"region,omitempty"`
	Status   string    `json:"status"`
	Delivery string    `json:"delivery"`
	Problem  string    `json:"problem,omitempty"` // why delivery failed
	ReadBy   []string  `json:"read_by,omitempty"`
	Link     string    `json:"link,omitempty"` // the console page to open, for a report
}

// oneLine keeps a value on one line and short enough for a message.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxNoticeText {
		s = s[:maxNoticeText] + "…"
	}
	return s
}

// text is the chat message: who, what, where and how serious. Nothing else goes out.
func (n Notice) text() string {
	// A report's words stay in the console: the chat message says only that there is something to read.
	if n.Kind == noticeReport {
		return fmt.Sprintf("Forgeline: %s %s. Open Notifications in the console to read it.", n.Who, n.Status)
	}
	head := "Forgeline: " + n.Who + " ran"
	switch n.Status {
	case noticePlanned:
		head = "Forgeline: " + n.Who + " is running"
	case noticeStopped:
		head = "Forgeline: " + n.Who + " was stopped from running"
	}
	where := n.Account
	if n.Region != "" {
		where += " (" + n.Region + ")"
	}
	tag := "worth knowing"
	if n.Kind == noticeDestructive {
		tag = "DESTRUCTIVE"
	}
	return fmt.Sprintf("%s %s on %s [%s]", head, n.What, strings.TrimSpace(where), tag)
}

// raise records a notice and tries to send it. A returned error means it could not be recorded: the caller must not
// run the change. A chat message that fails is not an error; it is stored on the notice.
func (s *Server) raise(ctx context.Context, n Notice) (Notice, error) {
	now := time.Now().UTC()
	n.ID = fmt.Sprintf("%020d-%s", now.UnixNano(), authn.NewID()[:6])
	n.Time = now
	n.Who, n.What, n.Account, n.Region = oneLine(n.Who), oneLine(n.What), oneLine(n.Account), oneLine(n.Region)
	if n.Status == "" {
		n.Status = noticePlanned
	}
	n.Delivery = deliveryOff
	n.ReadBy = nil
	if s.webhookSet(ctx) {
		if err := s.sendWebhook(ctx, n.text()); err != nil {
			n.Delivery, n.Problem = deliveryUndelivered, err.Error()
		} else {
			n.Delivery = deliverySent
		}
	}
	if err := s.docs.Put(context.WithoutCancel(ctx), kindNotice, n.ID, n); err != nil {
		s.log.Error("writing a notice", "err", err)
		return Notice{}, errors.New("could not record the change for the administrators, so it was not run")
	}
	return n, nil
}

// settle records how a change that was announced ended. It is best effort: the announcement is already kept.
func (s *Server) settle(ctx context.Context, id, status string) {
	var n Notice
	if err := s.docs.Get(ctx, kindNotice, id, &n); err != nil {
		return
	}
	n.Status = status
	if err := s.docs.Put(context.WithoutCancel(ctx), kindNotice, id, n); err != nil {
		s.log.Error("updating a notice", "err", err)
	}
}

func (s *Server) webhookSet(ctx context.Context) bool {
	_, ok := s.internalSecretValue(ctx, webhookSecret)
	return ok
}

// checkWebhook accepts an https address (http only for this machine, for trying it out) and says what is wrong.
func checkWebhook(raw string) (*url.URL, string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return nil, "the address is not a web address"
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && isLoopbackHost(u.Hostname())) {
		return nil, "the address must start with https://"
	}
	return u, ""
}

// sendWebhook posts one message in the form Slack and Microsoft Teams (Workflows) both take: {"text": "..."}.
func (s *Server) sendWebhook(ctx context.Context, text string) error {
	raw, ok := s.internalSecretValue(ctx, webhookSecret)
	if !ok {
		return errors.New("the chat address cannot be read")
	}
	u, bad := checkWebhook(raw)
	if u == nil {
		return errors.New(bad)
	}
	body, _ := json.Marshal(map[string]string{"text": text})
	ctx, cancel := context.WithTimeout(ctx, noticeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return errors.New("the chat address cannot be used")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := mcpHTTPClient(false, u.Scheme == "http").Do(req)
	if err != nil {
		// The address is a secret (it carries the key): say what failed, not where.
		return errors.New("could not reach the chat address")
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("the chat service answered %d", resp.StatusCode)
	}
	return nil
}

// NoticesJSON is the list an administrator reads.
type NoticesJSON struct {
	Notices []Notice `json:"notices"`
	Unread  int      `json:"unread"`
	Webhook bool     `json:"webhook"`
}

func (s *Server) handleNotices(w http.ResponseWriter, r *http.Request) {
	me := principalFrom(r.Context()).Name
	docs, err := s.docs.List(r.Context(), kindNotice, docstore.ListOptions{Desc: true, Limit: noticeListLimit})
	if err != nil {
		s.internalError(w, "reading notifications", err)
		return
	}
	list, err := docstore.Decode[Notice](docs)
	if err != nil {
		s.internalError(w, "reading notifications", err)
		return
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].ID > list[j].ID })
	out := NoticesJSON{Notices: list, Webhook: s.webhookSet(r.Context())}
	for _, n := range list {
		if !readBy(n, me) {
			out.Unread++
		}
	}
	if out.Notices == nil {
		out.Notices = []Notice{}
	}
	writeJSON(w, http.StatusOK, out)
}

func readBy(n Notice, who string) bool {
	for _, r := range n.ReadBy {
		if r == who {
			return true
		}
	}
	return false
}

// handleNoticesRead marks every notice as seen by the person asking. Each administrator has their own unread count.
func (s *Server) handleNoticesRead(w http.ResponseWriter, r *http.Request) {
	me := principalFrom(r.Context()).Name
	docs, err := s.docs.List(r.Context(), kindNotice, docstore.ListOptions{Desc: true, Limit: noticeListLimit})
	if err != nil {
		s.internalError(w, "reading notifications", err)
		return
	}
	list, err := docstore.Decode[Notice](docs)
	if err != nil {
		s.internalError(w, "reading notifications", err)
		return
	}
	for _, n := range list {
		if readBy(n, me) {
			continue
		}
		n.ReadBy = append(n.ReadBy, me)
		if err := s.docs.Put(r.Context(), kindNotice, n.ID, n); err != nil {
			s.internalError(w, "marking notifications as read", err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"unread": 0})
}

type webhookReq struct {
	URL string `json:"url"`
}

// handlePutWebhook sets the chat address. It is kept sealed in the vault and is never shown again.
func (s *Server) handlePutWebhook(w http.ResponseWriter, r *http.Request) {
	var req webhookReq
	if !readJSON(w, r, &req) {
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if _, bad := checkWebhook(req.URL); bad != "" {
		writeError(w, http.StatusBadRequest, bad)
		return
	}
	p := principalFrom(r.Context())
	if _, _, err := s.putSecret(r.Context(), p.Name, webhookSecret, req.URL, "Chat address for administrator notifications"); err != nil {
		s.internalError(w, "saving the chat address", err)
		return
	}
	s.auditReq(r, "notify.webhook.set", "", "", true)
	writeJSON(w, http.StatusOK, map[string]any{"webhook": true})
}

func (s *Server) handleDeleteWebhook(w http.ResponseWriter, r *http.Request) {
	if err := s.docs.Delete(r.Context(), kindSecret, webhookSecret); err != nil && !errors.Is(err, docstore.ErrNotFound) {
		s.internalError(w, "removing the chat address", err)
		return
	}
	s.auditReq(r, "notify.webhook.remove", "", "", true)
	writeJSON(w, http.StatusOK, map[string]any{"webhook": false})
}

// handleTestWebhook sends one message so an administrator can see it arrive. It is not kept as a notice.
func (s *Server) handleTestWebhook(w http.ResponseWriter, r *http.Request) {
	if !s.webhookSet(r.Context()) {
		writeError(w, http.StatusBadRequest, "no chat address is set")
		return
	}
	p := principalFrom(r.Context())
	if err := s.sendWebhook(r.Context(), "Forgeline: a test message from "+oneLine(p.Name)+". Alerts for destructive changes will arrive here."); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	s.auditReq(r, "notify.webhook.test", "", "", true)
	writeJSON(w, http.StatusOK, map[string]any{"sent": true})
}
