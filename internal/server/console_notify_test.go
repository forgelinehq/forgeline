package server

import (
	"context"
	"errors"

	"encoding/json"
	"github.com/forgelinehq/forgeline/internal/docstore"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/forgelinehq/forgeline/internal/authn"
)

// chatHook is a stand-in chat service: it keeps what it was sent and answers with a chosen status.
type chatHook struct {
	mu     sync.Mutex
	status int
	got    []string
	srv    *httptest.Server
}

func newChatHook(t *testing.T) *chatHook {
	c := &chatHook{status: 200}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]string
		_ = json.Unmarshal(b, &m)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.got = append(c.got, m["text"])
		w.WriteHeader(c.status)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *chatHook) messages() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.got...)
}

func noticeList(t *testing.T, b *browser) NoticesJSON {
	t.Helper()
	var out NoticesJSON
	if err := json.Unmarshal(b.expect(200, "GET", "/v1/notifications", nil), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNoticeIsKeptBeforeAnythingRunsAndSentToChat(t *testing.T) {
	h := newConsoleHarness(t)
	admin := h.adminBrowser("ada")
	chat := newChatHook(t)
	admin.expect(200, "PUT", "/v1/notifications/webhook", map[string]string{"url": chat.srv.URL + "/hook?key=SECRETKEY"})

	n, err := h.srv.raise(t.Context(), Notice{Who: "dev1", Kind: noticeDestructive, What: "ec2 TerminateInstances i-0abc", Account: "dev-account", Region: "ap-south-1"})
	if err != nil {
		t.Fatal(err)
	}
	if n.Status != noticePlanned || n.Delivery != deliverySent {
		t.Fatalf("a notice is written as planned and sent: %+v", n)
	}
	msgs := chat.messages()
	if len(msgs) != 1 || !strings.Contains(msgs[0], "dev1") || !strings.Contains(msgs[0], "TerminateInstances i-0abc") || !strings.Contains(msgs[0], "dev-account (ap-south-1)") || !strings.Contains(msgs[0], "DESTRUCTIVE") {
		t.Fatalf("the message says who, what, where and how serious: %q", msgs)
	}
	if strings.Contains(msgs[0], "SECRETKEY") {
		t.Fatalf("the chat address leaked into the message: %q", msgs)
	}

	h.srv.settle(t.Context(), n.ID, noticeDone)
	l := noticeList(t, admin)
	if len(l.Notices) != 1 || l.Notices[0].Status != noticeDone || l.Unread != 1 || !l.Webhook {
		t.Fatalf("list after settling: %+v", l)
	}
}

func TestNoticeThatCannotBeDeliveredIsShownAsUndelivered(t *testing.T) {
	h := newConsoleHarness(t)
	admin := h.adminBrowser("ada")
	chat := newChatHook(t)
	chat.status = 500
	admin.expect(200, "PUT", "/v1/notifications/webhook", map[string]string{"url": chat.srv.URL + "/hook?key=SECRETKEY"})

	n, err := h.srv.raise(t.Context(), Notice{Who: "dev1", Kind: noticeNotable, What: "iam CreateRole", Account: "a"})
	if err != nil {
		t.Fatalf("a failed message must not stop the change: %v", err)
	}
	if n.Delivery != deliveryUndelivered || !strings.Contains(n.Problem, "500") || strings.Contains(n.Problem, "SECRETKEY") {
		t.Fatalf("undelivered, with a reason that does not carry the address: %+v", n)
	}
	l := noticeList(t, admin)
	if len(l.Notices) != 1 || l.Notices[0].Delivery != deliveryUndelivered {
		t.Fatalf("the notice is kept and marked: %+v", l)
	}
}

func TestNoticeWithNoChatAddressIsOnlyInTheList(t *testing.T) {
	h := newConsoleHarness(t)
	admin := h.adminBrowser("ada")
	n, err := h.srv.raise(t.Context(), Notice{Who: "dev1", Kind: noticeNotable, What: "iam CreateRole", Account: "a"})
	if err != nil || n.Delivery != deliveryOff {
		t.Fatalf("no webhook set: %+v %v", n, err)
	}
	if l := noticeList(t, admin); l.Webhook || len(l.Notices) != 1 {
		t.Fatalf("%+v", l)
	}
}

func TestNoticeIsNotRunWhenItCannotBeRecorded(t *testing.T) {
	h := newConsoleHarness(t)
	broken := &Server{docs: failingPuts{h.srv.docs}, log: h.srv.log, vault: h.srv.vault}
	if _, err := broken.raise(t.Context(), Notice{Who: "dev1", Kind: noticeDestructive, What: "ec2 TerminateInstances i-1", Account: "a"}); err == nil || !strings.Contains(err.Error(), "not run") {
		t.Fatalf("a notice that cannot be written must stop the change: %v", err)
	}
}

func TestEachAdministratorHasTheirOwnUnreadCount(t *testing.T) {
	h := newConsoleHarness(t)
	ada := h.adminBrowser("ada")
	ada.createUser("bob", authn.Admin)
	bo := h.login("bob")
	if _, err := h.srv.raise(t.Context(), Notice{Who: "dev1", Kind: noticeNotable, What: "iam CreateRole", Account: "a"}); err != nil {
		t.Fatal(err)
	}
	ada.expect(200, "POST", "/v1/notifications/read", nil)
	if l := noticeList(t, ada); l.Unread != 0 {
		t.Fatalf("ada read it: %+v", l)
	}
	if l := noticeList(t, bo); l.Unread != 1 {
		t.Fatalf("bo has not: %+v", l)
	}
}

func TestOnlyAdministratorsSeeNoticesOrSetTheChatAddress(t *testing.T) {
	h := newConsoleHarness(t)
	admin := h.adminBrowser("ada")
	admin.createUser("dev", authn.Developer)
	dev := h.login("dev")
	for _, c := range [][2]string{{"GET", "/v1/notifications"}, {"POST", "/v1/notifications/read"}, {"PUT", "/v1/notifications/webhook"}, {"DELETE", "/v1/notifications/webhook"}, {"POST", "/v1/notifications/webhook/test"}} {
		dev.expect(403, c[0], c[1], map[string]string{"url": "https://example.com/x"})
	}
}

func TestChatAddressMustBeHTTPSAndIsNeverShownAgain(t *testing.T) {
	h := newConsoleHarness(t)
	admin := h.adminBrowser("ada")
	for _, bad := range []string{"", "ftp://x.example/h", "http://example.com/h", "https://user:pw@example.com/h", "not a url", "https:///h"} {
		admin.expect(400, "PUT", "/v1/notifications/webhook", map[string]string{"url": bad})
	}
	admin.expect(400, "POST", "/v1/notifications/webhook/test", nil) // none set yet
	chat := newChatHook(t)
	admin.expect(200, "PUT", "/v1/notifications/webhook", map[string]string{"url": chat.srv.URL + "/hook?key=SECRETKEY"})
	admin.expect(200, "POST", "/v1/notifications/webhook/test", nil)
	if len(chat.messages()) != 1 {
		t.Fatalf("the test message was not sent: %q", chat.messages())
	}
	// Not in the notifications list, the secrets list or the audit log.
	for _, p := range []string{"/v1/notifications", "/v1/secrets", "/v1/audit"} {
		if b := admin.expect(200, "GET", p, nil); strings.Contains(string(b), "SECRETKEY") {
			t.Fatalf("%s shows the chat address", p)
		}
	}
	if b := admin.expect(200, "GET", "/v1/audit?action=notify", nil); !strings.Contains(string(b), "notify.webhook.set") || !strings.Contains(string(b), "notify.webhook.test") {
		t.Fatalf("setting and testing are audited: %s", b)
	}
	admin.expect(200, "DELETE", "/v1/notifications/webhook", nil)
	if l := noticeList(t, admin); l.Webhook {
		t.Fatal("removed, but still reported as set")
	}
	// A pipeline cannot ask for it.
	if _, ok := h.srv.stepSecrets(t.Context())[webhookSecret]; ok {
		t.Fatal("the chat address is offered to steps")
	}
}

func TestChatAddressOnAPrivateNetworkIsRefused(t *testing.T) {
	h := newConsoleHarness(t)
	admin := h.adminBrowser("ada")
	admin.expect(200, "PUT", "/v1/notifications/webhook", map[string]string{"url": "https://169.254.169.254/latest"})
	n, err := h.srv.raise(t.Context(), Notice{Who: "d", Kind: noticeNotable, What: "x y", Account: "a"})
	if err != nil || n.Delivery != deliveryUndelivered {
		t.Fatalf("a private address must not be reached: %+v %v", n, err)
	}
}

// failingPuts is a document store that cannot write notices.
type failingPuts struct{ docstore.Store }

func (f failingPuts) Put(ctx context.Context, kind, id string, v any) error {
	if kind == kindNotice {
		return errors.New("disk full")
	}
	return f.Store.Put(ctx, kind, id, v)
}

func TestUnreachableChatAddressIsNotRepeatedInTheReason(t *testing.T) {
	h := newConsoleHarness(t)
	admin := h.adminBrowser("ada")
	chat := newChatHook(t)
	admin.expect(200, "PUT", "/v1/notifications/webhook", map[string]string{"url": chat.srv.URL + "/hook?key=SECRETKEY"})
	chat.srv.Close()
	n, err := h.srv.raise(t.Context(), Notice{Who: "d", Kind: noticeNotable, What: "x y", Account: "a"})
	if err != nil || n.Delivery != deliveryUndelivered || n.Problem == "" || strings.Contains(n.Problem, "SECRETKEY") || strings.Contains(n.Problem, "127.0.0.1") {
		t.Fatalf("the reason must not carry the address: %+v %v", n, err)
	}
}

func TestReadingTwiceMarksOnce(t *testing.T) {
	h := newConsoleHarness(t)
	ada := h.adminBrowser("ada")
	if _, err := h.srv.raise(t.Context(), Notice{Who: "d", Kind: noticeNotable, What: "x y", Account: "a"}); err != nil {
		t.Fatal(err)
	}
	ada.expect(200, "POST", "/v1/notifications/read", nil)
	ada.expect(200, "POST", "/v1/notifications/read", nil)
	if l := noticeList(t, ada); len(l.Notices[0].ReadBy) != 1 {
		t.Fatalf("read_by: %v", l.Notices[0].ReadBy)
	}
}
