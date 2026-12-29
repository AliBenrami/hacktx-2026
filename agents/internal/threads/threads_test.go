package threads

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/khangdoan514/hacktx-2026/agents/internal/opencode"
)

type fake struct {
	release  chan struct{}
	prompted chan string
	messages []opencode.Message
	title    string
	agent    string
}

func (f *fake) CreateSession(_ context.Context, _, title, agent, _, _ string) (opencode.Session, error) {
	f.title, f.agent = title, agent
	return opencode.Session{ID: "ses_1"}, nil
}
func (f *fake) Prompt(_ context.Context, _, text string) error { f.prompted <- text; return nil }
func (f *fake) Wait(ctx context.Context, _ string) error {
	select {
	case <-f.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (f *fake) Messages(context.Context, string) ([]opencode.Message, error) { return f.messages, nil }
func (f *fake) Interrupt(context.Context, string) error                      { return nil }

func do(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	return rec
}

func msg(kind string, parts ...map[string]any) opencode.Message {
	m := opencode.Message{ID: kind, Type: kind}
	for _, p := range parts {
		m.Content = append(m.Content, opencode.Part{Type: p["type"].(string), Text: str(p["text"]), Name: str(p["name"]), State: map[string]any{"status": "completed"}})
	}
	return m
}

func str(v any) string { s, _ := v.(string); return s }

func TestTranscriptIncludesTopLevelUserText(t *testing.T) {
	messages := transcript([]opencode.Message{
		msg("assistant", map[string]any{"type": "text", "text": "OK"}),
		{ID: "user-1", Type: "user", Text: "Reply with OK only."},
	})
	if len(messages) != 2 || messages[0].Role != "user" || messages[0].Text != "Reply with OK only." || messages[1].Text != "OK" {
		t.Fatalf("unexpected transcript: %+v", messages)
	}
}

func TestTranscriptShowsOriginalUserTextWithAttachmentContext(t *testing.T) {
	context := "What are the values?" + attachmentContextPreamble + "\n\n--- File alpha.txt ---\nsecret file text"
	for _, message := range []opencode.Message{
		{ID: "new", Type: "user", Text: context, Metadata: map[string]any{"nmc3_display_text": "What are the values?"}},
		{ID: "old", Type: "user", Text: context},
	} {
		got := transcript([]opencode.Message{message})
		if len(got) != 1 || got[0].Text != "What are the values?" {
			t.Fatalf("attachment context leaked into transcript: %+v", got)
		}
	}
}

func TestTranscriptIncludesOpenCodeToolContent(t *testing.T) {
	message := opencode.Message{ID: "assistant-tool", Type: "assistant"}
	message.Content = append(message.Content, opencode.Part{Type: "tool", Name: "shell", State: map[string]any{
		"status":  "completed",
		"input":   map[string]any{"command": "pwd"},
		"content": []any{map[string]any{"type": "text", "text": "/work"}},
	}})
	got := transcript([]opencode.Message{message})
	if len(got) != 1 || len(got[0].Tools) != 1 || got[0].Tools[0].Output != "/work" {
		t.Fatalf("tool output missing: %+v", got)
	}
}

func TestThreadLifecycle(t *testing.T) {
	f := &fake{release: make(chan struct{}), prompted: make(chan string, 1)}
	h := New(f, "/work", "thread", "meta/model")

	rec := do(h, http.MethodPost, "/v1/threads", `{"title":"Hello"}`)
	if rec.Code != http.StatusCreated || f.agent != "thread" || f.title != "Hello" {
		t.Fatalf("create: %d agent=%q title=%q", rec.Code, f.agent, f.title)
	}

	if rec := do(h, http.MethodPost, "/v1/threads/ses_1/messages", `{"text":"  "}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty text: %d", rec.Code)
	}
	if rec := do(h, http.MethodPost, "/v1/threads/ses_1/messages", `{"text":"hi"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("send: %d", rec.Code)
	}
	if got := <-f.prompted; got != "hi" {
		t.Fatalf("prompt = %q", got)
	}
	if rec := do(h, http.MethodPost, "/v1/threads/ses_1/messages", `{"text":"again"}`); rec.Code != http.StatusConflict {
		t.Fatalf("second send while busy: %d", rec.Code)
	}

	f.messages = []opencode.Message{
		msg("assistant", map[string]any{"type": "tool", "name": "catalog_search"}, map[string]any{"type": "text", "text": "done"}),
		msg("user", map[string]any{"type": "text", "text": "hi"}),
	}
	var th Thread
	_ = json.Unmarshal(do(h, http.MethodGet, "/v1/threads/ses_1", "").Body.Bytes(), &th)
	if !th.Busy || len(th.Messages) != 2 || th.Messages[0].Role != "user" || th.Messages[1].Tools[0].Name != "catalog_search" {
		t.Fatalf("busy transcript: %+v", th)
	}

	close(f.release)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_ = json.Unmarshal(do(h, http.MethodGet, "/v1/threads/ses_1", "").Body.Bytes(), &th)
		if !th.Busy {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("thread stayed busy after the turn finished")
}

func TestRejectsBadIDs(t *testing.T) {
	h := New(&fake{}, "/work", "thread", "meta/model")
	if rec := do(h, http.MethodGet, "/v1/threads/..%2Fapi", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("bad id: %d", rec.Code)
	}
}

type guarded struct {
	fake
	authErr error
}

func (g *guarded) AuthorizeSession(context.Context, string) error { return g.authErr }

type ownerStore struct {
	Store
	principal string
}

func (s ownerStore) Get(_ context.Context, id, _, principal string) (Thread, error) {
	if principal != s.principal {
		return Thread{}, errors.New("not found")
	}
	return Thread{ID: id, Title: "Legacy"}, nil
}

func TestLegacyThreadOpensOnlyForStoredOwner(t *testing.T) {
	for _, tc := range []struct {
		name    string
		authErr error
		user    string
		want    int
	}{
		{"untagged session, stored owner", opencode.ErrUnownedSession, "cam", http.StatusOK},
		{"untagged session, other employee", opencode.ErrUnownedSession, "ada", http.StatusNotFound},
		{"session tagged for someone else", errors.New("thread does not belong to this employee"), "cam", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := New(&guarded{authErr: tc.authErr}, "/work", "thread", "meta/model", ownerStore{principal: "cam"})
			req := httptest.NewRequest(http.MethodGet, "/v1/threads/ses_1", nil)
			req.Header.Set("X-NMC3-User", tc.user)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.want, rec.Body)
			}
		})
	}
}

func (ownerStore) Files(context.Context, string, string, string) ([]Attachment, error) {
	return nil, nil
}

func (ownerStore) Save(context.Context, Thread) error { return nil }

type askingBackend struct {
	*fake
	agent   string
	pending []opencode.PermissionRequest
	replies []string
}

func (b *askingBackend) CreateSession(_ context.Context, _, _, agent, _, _ string) (opencode.Session, error) {
	b.agent = agent
	return opencode.Session{ID: "ses_1"}, nil
}
func (b *askingBackend) PermissionRequests(context.Context, string) ([]opencode.PermissionRequest, error) {
	return b.pending, nil
}
func (b *askingBackend) ReplyPermission(_ context.Context, _, id, decision string) error {
	b.replies = append(b.replies, id+":"+decision)
	return nil
}

func TestOnlyOperatorsReachTheMachine(t *testing.T) {
	backend := &askingBackend{fake: &fake{}, pending: []opencode.PermissionRequest{
		{ID: "per_shell", Action: "shell"}, {ID: "per_issue", Action: "tools_github_create_issue"},
	}}
	h := New(backend, "/work", "thread", "demo/scripted")
	as := func(roles, path, body string) int {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("X-NMC3-Roles", roles)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	for _, tc := range []struct{ roles, want string }{
		{"requester", "thread"}, {"requester,ai_engineer", "thread"}, {"", "thread"},
		{"operator", "thread-operator"}, {"requester, administrator", "thread-operator"},
	} {
		if code := as(tc.roles, "/v1/threads", `{}`); code != http.StatusCreated || backend.agent != tc.want {
			t.Fatalf("%q: %d %s, want %s", tc.roles, code, backend.agent, tc.want)
		}
	}
	reply := func(roles, request, decision string) int {
		return as(roles, "/v1/threads/ses_1/permissions/"+request+"/reply", `{"decision":"`+decision+`"}`)
	}
	if code := reply("requester", "per_shell", "once"); code != http.StatusForbidden {
		t.Fatalf("requester approved a shell command: %d", code)
	}
	if code := reply("requester", "per_unknown", "once"); code != http.StatusForbidden {
		t.Fatalf("requester approved an unknown request: %d", code)
	}
	for _, ok := range [][3]string{{"requester", "per_shell", "reject"}, {"requester", "per_issue", "once"}, {"operator", "per_shell", "once"}} {
		if code := reply(ok[0], ok[1], ok[2]); code != http.StatusOK {
			t.Fatalf("%v: %d", ok, code)
		}
	}
	if got := strings.Join(backend.replies, " "); got != "per_shell:reject per_issue:once per_shell:once" {
		t.Fatalf("replies %s", got)
	}
}

type startingBackend struct {
	*fake
	waiting chan struct{}
	stopped chan error
}

func (b *startingBackend) Prompt(ctx context.Context, _, _ string) error {
	close(b.waiting)
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
	}
	b.stopped <- ctx.Err()
	return ctx.Err()
}

// Stop has to reach a turn whose prompt has not been sent yet.
func TestStopReachesATurnThatIsStillStarting(t *testing.T) {
	b := &startingBackend{fake: &fake{release: make(chan struct{})}, waiting: make(chan struct{}), stopped: make(chan error, 1)}
	h := New(b, t.TempDir(), "", "a/b")
	if rec := do(h, "POST", "/v1/threads", `{}`); rec.Code >= 300 {
		t.Fatal(rec.Body)
	}
	if rec := do(h, "POST", "/v1/threads/ses_1/messages", `{"text":"hi"}`); rec.Code != http.StatusAccepted {
		t.Fatal(rec.Body)
	}
	<-b.waiting
	if rec := do(h, "POST", "/v1/threads/ses_1/interrupt", ``); rec.Code != http.StatusOK {
		t.Fatal(rec.Body)
	}
	if err := <-b.stopped; err == nil {
		t.Fatal("the turn kept going")
	}
}

type slowStop struct {
	*fake
	entered, finish chan struct{}
}

func (b *slowStop) Interrupt(context.Context, string) error {
	close(b.entered)
	<-b.finish
	return nil
}

// A stop still on its way must not reach the next turn.
func TestThreadStaysBusyUntilStopped(t *testing.T) {
	b := &slowStop{fake: &fake{release: make(chan struct{}), prompted: make(chan string, 2)}, entered: make(chan struct{}), finish: make(chan struct{})}
	h := New(b, t.TempDir(), "", "a/b")
	do(h, "POST", "/v1/threads", `{}`)
	do(h, "POST", "/v1/threads/ses_1/messages", `{"text":"one"}`)
	<-b.prompted
	stopped := make(chan struct{})
	go func() { do(h, "POST", "/v1/threads/ses_1/interrupt", ``); close(stopped) }()
	<-b.entered
	time.Sleep(50 * time.Millisecond) // long enough for the cancelled turn to end
	if rec := do(h, "POST", "/v1/threads/ses_1/messages", `{"text":"two"}`); rec.Code != http.StatusConflict {
		t.Fatalf("a new turn started during the stop: %d", rec.Code)
	}
	close(b.finish)
	<-stopped
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if do(h, "POST", "/v1/threads/ses_1/messages", `{"text":"two"}`).Code == http.StatusAccepted {
			close(b.release)
			return
		}
	}
	t.Fatal("the thread stayed busy")
}

// A stop that arrives just after a turn ends must not reach the next one either.
func TestNoTurnStartsWhileAStopIsUnderWay(t *testing.T) {
	b := &slowStop{fake: &fake{release: make(chan struct{}), prompted: make(chan string, 1)}, entered: make(chan struct{}), finish: make(chan struct{})}
	h := New(b, t.TempDir(), "", "a/b")
	do(h, "POST", "/v1/threads", `{}`)
	stopped := make(chan struct{})
	go func() { do(h, "POST", "/v1/threads/ses_1/interrupt", ``); close(stopped) }()
	<-b.entered
	if rec := do(h, "POST", "/v1/threads/ses_1/messages", `{"text":"next"}`); rec.Code != http.StatusConflict {
		t.Fatalf("started during a stop: %d", rec.Code)
	}
	close(b.finish)
	<-stopped
	if rec := do(h, "POST", "/v1/threads/ses_1/messages", `{"text":"next"}`); rec.Code != http.StatusAccepted {
		t.Fatalf("refused after the stop: %d", rec.Code)
	}
	close(b.release)
}
