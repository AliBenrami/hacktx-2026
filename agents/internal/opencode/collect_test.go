package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/khangdoan514/hacktx-2026/agents/internal/contracts"
	"github.com/khangdoan514/hacktx-2026/agents/internal/toolpacks"
)

// teamBackend plays OpenCode for a lead with one background specialist. The
// lead goes idle right after launching it, the specialist waits on an approval,
// and its report wakes the lead for the final answer.
type teamBackend struct {
	mu          sync.Mutex
	decision    string
	interrupted []string
	slow        bool // answer late, and hold /wait open as OpenCode does
}

const (
	toolsUp    = `{"data":[{"name":"catalog","status":{"status":"connected"}},{"name":"tools","status":{"status":"connected"}}]}`
	leadLaunch = `{"id":"m2","type":"assistant","content":[{"type":"tool","id":"call_1","name":"subagent","state":{"status":"completed","input":{"agent":"writer"},"metadata":{"sessionID":"ses-child","status":"running"}}}]}`
	leadIdle   = `{"id":"i1","type":"idle","outcome":"succeeded"}`
	report     = `{"id":"s1","type":"synthetic","metadata":{"source":"subagent","childID":"ses-child","state":"completed"},"text":"<background-result/>"}`
	answer     = `{"id":"m3","type":"assistant","content":[{"type":"text","text":"{\"ok\":true}"}]}`
	lastIdle   = `{"id":"i2","type":"idle","outcome":"succeeded"}`
)

func (b *teamBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if b.slow {
		if strings.HasSuffix(r.URL.Path, "/wait") {
			<-r.Context().Done()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	data := func(s string) { _, _ = w.Write([]byte(`{"data":` + s + `}`)) }
	path := strings.TrimPrefix(r.URL.Path, "/api/session")
	switch {
	case path == "/api/mcp":
		_, _ = w.Write([]byte(toolsUp))
	case path == "" && r.Method == http.MethodGet: // sessions the lead launched
		data(`[{"id":"ses-child"}]`)
	case path == "":
		data(`{"id":"ses-lead"}`)
	case strings.HasSuffix(path, "/reply"):
		var body struct{ Decision string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		b.decision = body.Decision
		w.WriteHeader(http.StatusNoContent)
	case strings.HasSuffix(path, "/interrupt"):
		b.interrupted = append(b.interrupted, strings.TrimSuffix(strings.TrimPrefix(path, "/"), "/interrupt"))
		w.WriteHeader(http.StatusNoContent)
	case path == "/ses-child/permission" && b.decision == "":
		data(`[{"id":"per_1","sessionID":"ses-child","action":"tools_github_create_issue","metadata":{"input":{"owner":"o","repo":"r","title":"T","body":"B"}}}]`)
	case strings.HasSuffix(path, "/permission"):
		data(`[]`)
	case path == "/ses-lead/message" && b.decision == "":
		data(`[` + leadIdle + `,` + leadLaunch + `]`)
	case path == "/ses-lead/message":
		data(`[` + strings.Join([]string{lastIdle, answer, report, leadIdle, leadLaunch}, ",") + `]`)
	case path == "/ses-child/message":
		state := `{"status":"running","input":{}}`
		if b.decision == "once" {
			state = `{"status":"completed","input":{}}`
		} else if b.decision == "reject" {
			state = `{"status":"error","input":{},"error":{"type":"permission.rejected","message":"no"}}`
		}
		data(`[{"id":"c1","type":"assistant","content":[{"type":"tool","id":"call_1","name":"tools_github_create_issue","state":` + state + `}]}]`)
	case path == "/ses-child" && b.decision == "":
		data(`{"id":"ses-child","tokens":{"input":10,"output":1}}`)
	case path == "/ses-child":
		data(`{"id":"ses-child","outcome":"succeeded","tokens":{"input":10,"output":1}}`)
	case path == "/ses-lead":
		data(`{"id":"ses-lead","outcome":"succeeded","tokens":{"input":20,"output":2}}`)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func startTeam(t *testing.T, limits contracts.Limits) (*Coordinator, *memory, *teamBackend, contracts.Run) {
	t.Helper()
	return startTeamOn(t, limits, &teamBackend{})
}

func startTeamOn(t *testing.T, limits contracts.Limits, backend *teamBackend) (*Coordinator, *memory, *teamBackend, contracts.Run) {
	t.Helper()
	c, mem := team(t, backend)
	run, err := c.Start(toolpacks.WithOwner(context.Background(), "org:ada"), contracts.StartRunRequest{AgentID: "lead", AgentVersion: "2.0.0", Input: json.RawMessage(`{}`), Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	return c, mem, backend, run
}

// team is a coordinator with a published lead and writer. Ada has connected GitHub.
func team(t *testing.T, backend http.Handler) (*Coordinator, *memory) {
	t.Helper()
	previous := budgetPollInterval
	budgetPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { budgetPollInterval = previous })
	tools := t.TempDir()
	t.Setenv("NMC3_TOOLS_DIR", tools)
	if err := toolpacks.NewStore(tools).ForOwner("org:ada").Put("github", toolpacks.Credential{Kind: "token", AccessToken: "x"}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(backend)
	t.Cleanup(server.Close)
	client, err := NewClient(server.URL, "secret", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	ok := json.RawMessage(`{"type":"object","required":["ok"],"properties":{"ok":{"type":"boolean"}}}`)
	object := json.RawMessage(`{"type":"object"}`)
	source := func(context.Context) ([]contracts.AgentDefinition, error) {
		return []contracts.AgentDefinition{
			{ID: "lead", Version: "2.0.0", Name: "Lead", Role: "orchestrator", InputSchema: object, OutputSchema: ok, AllowedDelegates: []string{"writer"}, Limits: openLimits()},
			{ID: "writer", Version: "2.0.0", Name: "Writer", Role: "specialist", InputSchema: object, OutputSchema: object, AllowedTools: []string{"github.create_issue"}, Limits: openLimits()},
		}, nil
	}
	mem := newMemory()
	c, err := New(testDefs(), client, mem, mem, agentsDir(t), "demo/scripted", source)
	if err != nil {
		t.Fatal(err)
	}
	return c, mem
}

func waitApproval(t *testing.T, c *Coordinator, id string) contracts.RunApproval {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if held := c.Approvals(id); len(held) == 1 {
			return held[0]
		}
	}
	t.Fatal("no approval was requested")
	return contracts.RunApproval{}
}

func TestRunWaitsForSpecialistAndApproval(t *testing.T) {
	for _, approve := range []bool{true, false} {
		limits := openLimits()
		limits.TimeoutSeconds = 1
		c, mem, backend, run := startTeam(t, limits)
		held := waitApproval(t, c, run.ID)
		if held.AgentID != "writer" || held.ToolID != "github.create_issue" || !strings.Contains(string(held.Input), `"title":"T"`) {
			t.Fatalf("approval=%+v", held)
		}
		// Longer than the run's own limit: waiting for a person is not work.
		time.Sleep(1200 * time.Millisecond)
		live, _ := mem.Get(context.Background(), run.ID)
		if live.State != contracts.StateRunning || len(live.Invocations) != 2 || live.Invocations[1].State != contracts.StateRunning {
			t.Fatalf("live run=%+v", live)
		}
		if err := c.DecideApproval(context.Background(), run.ID, held.ID, "ada", approve); err != nil {
			t.Fatal(err)
		}
		if err := c.DecideApproval(context.Background(), run.ID, held.ID, "ada", approve); err == nil {
			t.Fatal("the same request was decided twice")
		}
		done := waitRun(t, mem, run.ID)
		if done.State != contracts.StateSucceeded || done.ActorID != "ada" || done.TenantID != "org" {
			t.Fatalf("run=%+v", done)
		}
		if done.Usage.InputTokens != 30 || len(done.Invocations) != 2 || done.Invocations[1].State != contracts.StateSucceeded || done.Invocations[1].ID != live.Invocations[1].ID {
			t.Fatalf("usage=%+v invocations=%+v", done.Usage, done.Invocations)
		}
		want, event := "once", "APPROVAL_GRANTED"
		if !approve {
			want, event = "reject", "APPROVAL_REJECTED"
		}
		backend.mu.Lock()
		if backend.decision != want {
			t.Fatalf("decision=%s", backend.decision)
		}
		backend.mu.Unlock()
		events, _ := mem.List(context.Background(), run.ID, 0)
		found := false
		for _, e := range events {
			found = found || e.Type == event && strings.Contains(string(e.Data), `"decided_by":"ada"`)
		}
		if !found {
			t.Fatalf("no %s in %+v", event, events)
		}
		last := done.ToolInvocations[len(done.ToolInvocations)-1]
		if rejected := last.Error != nil && last.Error.Code == contracts.ErrToolNotAllowed; rejected == approve {
			t.Fatalf("approve=%v tool=%+v", approve, last)
		}
	}
}

func TestCancelStopsTheWholeTeam(t *testing.T) {
	t.Run("quick", func(t *testing.T) { cancelTeam(t, false) })
	for range 12 { // the cancel races the wait, so once proves little
		t.Run("slow", func(t *testing.T) { cancelTeam(t, true) })
	}
}

func cancelTeam(t *testing.T, slow bool) {
	c, mem, backend, run := startTeamOn(t, openLimits(), &teamBackend{slow: slow})
	waitApproval(t, c, run.ID)
	if err := c.Cancel(context.Background(), run.ID); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if got, _ := mem.Get(context.Background(), run.ID); got.State == contracts.StateCancelled {
			backend.mu.Lock()
			defer backend.mu.Unlock()
			if strings.Join(backend.interrupted, " ") != "ses-lead ses-child" {
				t.Fatalf("interrupted %v", backend.interrupted)
			}
			return
		}
	}
	t.Fatal("run was not cancelled")
}

func TestMissingConnectionStopsBeforeStart(t *testing.T) {
	c, _ := team(t, &teamBackend{})
	_, err := c.Start(toolpacks.WithOwner(context.Background(), "org:bob"), contracts.StartRunRequest{AgentID: "lead", AgentVersion: "2.0.0", Input: json.RawMessage(`{}`), Limits: openLimits()})
	if err == nil || !strings.Contains(err.Error(), "GitHub") {
		t.Fatalf("err=%v", err)
	}
}

func TestRejectedCallSaysSo(t *testing.T) {
	declined := map[string]any{"status": "error", "error": map[string]any{"type": "aborted", "message": "The user declined this tool call"}}
	if got := callError(contracts.ErrInternal, declined); got.Code != contracts.ErrApprovalRejected {
		t.Fatalf("%+v", got)
	}
	stopped := map[string]any{"status": "error", "error": map[string]any{"type": "aborted", "message": "Step interrupted"}}
	if got := callError(contracts.ErrInternal, stopped); got.Code != contracts.ErrInternal {
		t.Fatalf("%+v", got)
	}
}

func TestTeamToolCallsCountAgainstTheRun(t *testing.T) {
	call := Message{Type: "assistant", Content: []Part{{Type: "tool", Name: "tools_web_read_page"}, {Type: "tool", Name: "tools_web_read_page"}}}
	seen := observation{children: map[string]childReport{"a": {messages: []Message{call}}}}
	if stop := limitStop(openLimits(), contracts.Usage{}, seen); stop != nil {
		t.Fatalf("stopped inside the limit: %v", stop)
	}
	seen.children["b"] = childReport{messages: []Message{call}}
	if stop := limitStop(openLimits(), contracts.Usage{}, seen); stop == nil || stop.Code != contracts.ErrBudgetExceeded {
		t.Fatalf("four calls passed a limit of two: %v", stop)
	}
}

// OpenCode's list can be read just before an answer arrives and applied just after.
func TestAnsweredApprovalDoesNotComeBack(t *testing.T) {
	c, _ := team(t, &teamBackend{})
	run := contracts.Run{ID: "run-1"}
	entry := &inflightRun{approvals: map[string]contracts.RunApproval{}, answered: map[string]bool{"per_1": true}}
	run.OpenCodeSessionID = "ses-child"
	c.trackApprovals(context.Background(), run, "writer", observation{}, entry)
	if len(entry.approvals) != 0 {
		t.Fatalf("answered request is waiting again: %+v", entry.approvals)
	}
	entry.answered = map[string]bool{}
	c.trackApprovals(context.Background(), run, "writer", observation{}, entry)
	if len(entry.approvals) != 1 {
		t.Fatal("a new request was not tracked")
	}
}

// Work that starts without a record has no limits and cannot be cancelled.
func TestRunIsSavedBeforeWorkStarts(t *testing.T) {
	var prompts atomic.Int32
	c, mem := team(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/prompt"):
			prompts.Add(1)
			http.Error(w, "{}", http.StatusInternalServerError)
		case r.URL.Path == "/api/mcp":
			_, _ = w.Write([]byte(toolsUp))
		default:
			_, _ = w.Write([]byte(`{"data":{"id":"ses-lead"}}`))
		}
	}))
	req := contracts.StartRunRequest{AgentID: "lead", AgentVersion: "2.0.0", Input: json.RawMessage(`{}`), Limits: openLimits()}
	ctx := toolpacks.WithOwner(context.Background(), "org:ada")
	run, err := c.Start(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if done := waitRun(t, mem, run.ID); done.State != contracts.StateFailed || done.Error == nil || prompts.Load() != 1 {
		t.Fatalf("state=%s error=%v prompts=%d", done.State, done.Error, prompts.Load())
	}
	c.store = refusing{mem}
	if _, err := c.Start(ctx, req); err == nil || prompts.Load() != 1 {
		t.Fatalf("work started without a record: err=%v", err)
	}
}

// OpenCode answers without a tool server that is still starting.
func TestRunWaitsForItsToolServers(t *testing.T) {
	for _, end := range []string{"connected", "failed", "cancelled"} {
		t.Run(end, func(t *testing.T) {
			previous := toolServerPoll
			toolServerPoll = 5 * time.Millisecond
			defer func() { toolServerPoll = previous }()
			var ready atomic.Bool
			var polls, early, prompts atomic.Int32
			backend := &teamBackend{}
			c, mem := team(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/api/mcp":
					if polls.Add(1) == 1 { // configuration not read yet
						_, _ = w.Write([]byte(`{"data":[]}`))
						return
					}
					status := "pending"
					if ready.Load() {
						status = end
					}
					_, _ = w.Write([]byte(`{"data":[{"name":"catalog","status":{"status":"failed"}},{"name":"tools","status":{"status":"` + status + `"}}]}`))
					return
				case strings.HasSuffix(r.URL.Path, "/prompt"):
					prompts.Add(1)
					if !ready.Load() {
						early.Add(1)
					}
				}
				backend.ServeHTTP(w, r)
			}))
			run, err := c.Start(toolpacks.WithOwner(context.Background(), "org:ada"), contracts.StartRunRequest{AgentID: "lead", AgentVersion: "2.0.0", Input: json.RawMessage(`{}`), Limits: openLimits()})
			if err != nil {
				t.Fatal(err)
			}
			for polls.Load() < 3 {
				time.Sleep(time.Millisecond)
			}
			if end == "cancelled" {
				if err := c.Cancel(context.Background(), run.ID); err != nil {
					t.Fatal(err)
				}
				if done := waitRun(t, mem, run.ID); done.State != contracts.StateCancelled || prompts.Load() != 0 {
					t.Fatalf("state=%s prompts=%d", done.State, prompts.Load())
				}
				return
			}
			ready.Store(true)
			if end == "failed" {
				done := waitRun(t, mem, run.ID)
				if done.State != contracts.StateFailed || !strings.Contains(done.Error.Message, "tools server did not start") || prompts.Load() != 0 {
					t.Fatalf("state=%s error=%v prompts=%d", done.State, done.Error, prompts.Load())
				}
				return
			}
			waitApproval(t, c, run.ID)
			if early.Load() != 0 || prompts.Load() != 1 {
				t.Fatalf("early=%d prompts=%d", early.Load(), prompts.Load())
			}
			_ = c.Cancel(context.Background(), run.ID)
			waitRun(t, mem, run.ID)
		})
	}
}

type refusing struct{ contracts.RunStore }

func (refusing) Create(context.Context, contracts.Run) error { return errors.New("database is down") }

func TestSpecialistsKeepTheirModel(t *testing.T) {
	lead := contracts.AgentDefinition{ID: "lead", Version: "1.0.0", Role: "orchestrator", AllowedDelegates: []string{"a", "b"}, PreferredModel: "x/lead"}
	defs := map[string]contracts.AgentDefinition{
		"a@1.0.0": {ID: "a", Version: "1.0.0", Role: "specialist", PreferredModel: "x/own"},
		"b@1.0.0": {ID: "b", Version: "1.0.0", Role: "specialist"},
	}
	model := func(picked, id string) any {
		profiles, err := compileProfiles(lead, defs, picked)
		if err != nil {
			t.Fatal(err)
		}
		return profiles[id].(map[string]any)["model"]
	}
	if model("", "a") != "x/own" || model("", "b") != nil || model("x/run", "a") != "x/run" || model("x/run", "b") != "x/run" {
		t.Fatalf("%v %v %v", model("", "a"), model("", "b"), model("x/run", "a"))
	}
}

// A specialist launched after the last look at the run is still stopped.
func TestStopReachesASpecialistLaunchedLate(t *testing.T) {
	var mu sync.Mutex
	var stopped []string
	lists, refused := 0, false
	c, _ := team(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/api/session/"), "/interrupt"); ok {
			mu.Lock()
			defer mu.Unlock()
			if id == "ses-known" && !refused {
				refused = true
				http.Error(w, "{}", http.StatusServiceUnavailable)
				return
			}
			stopped = append(stopped, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if lists++; lists == 1 || r.URL.Query().Get("parentID") != "ses-lead" {
			http.Error(w, "{}", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"ses-known"},{"id":"ses-late"}]}`))
	}))
	c.stopTeam("ses-lead", []string{"ses-known"})
	if strings.Join(stopped, " ") != "ses-lead ses-known ses-late" {
		t.Fatalf("stopped %v", stopped)
	}
}

// A run that settles without its specialist's transcript has unchecked limits.
func TestUnreadableSpecialistFailsTheRun(t *testing.T) {
	backend := &teamBackend{decision: "once"}
	c, mem := team(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session/ses-child/message" {
			http.Error(w, "{}", http.StatusInternalServerError)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	run, err := c.Start(toolpacks.WithOwner(context.Background(), "org:ada"), contracts.StartRunRequest{AgentID: "lead", AgentVersion: "2.0.0", Input: json.RawMessage(`{}`), Limits: openLimits()})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitRun(t, mem, run.ID); done.State != contracts.StateFailed || !strings.Contains(done.Error.Message, "could not be read") {
		t.Fatalf("state=%s error=%v", done.State, done.Error)
	}
}

// The specialist's session alone shows it is over budget.
func TestLimitsHoldWithoutTheTranscript(t *testing.T) {
	backend := &teamBackend{} // waits for an approval, so only a limit can end it
	c, mem := team(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/session/ses-child/message" {
			http.Error(w, "{}", http.StatusInternalServerError)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	limits := openLimits()
	limits.MaxTokens = 25 // the lead uses 22, the specialist 11
	run, err := c.Start(toolpacks.WithOwner(context.Background(), "org:ada"), contracts.StartRunRequest{AgentID: "lead", AgentVersion: "2.0.0", Input: json.RawMessage(`{}`), Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	if done := waitRun(t, mem, run.ID); done.Error == nil || done.Error.Code != contracts.ErrBudgetExceeded {
		t.Fatalf("state=%s error=%v", done.State, done.Error)
	}
}

func TestPickedModelHoldsForTheTeam(t *testing.T) {
	child := childReport{}
	child.session.Model.ProviderID, child.session.Model.ID = "x", "big"
	seen := observation{children: map[string]childReport{"ses-child": child}}
	if modelStop("", seen) != nil || modelStop("x/big", seen) != nil {
		t.Fatal("stopped a run using the right model")
	}
	if stop := modelStop("x/small", seen); stop == nil || stop.Code != contracts.ErrAgentNotAllowed {
		t.Fatalf("%v", stop)
	}
}

// A cancel is accepted exactly when the run ends as cancelled, whenever it comes.
func TestAcceptedCancelIsTheOutcome(t *testing.T) {
	outcomes := map[contracts.State]int{}
	for i := range 60 {
		c, mem := team(t, &teamBackend{decision: "once"})
		run, err := c.Start(toolpacks.WithOwner(context.Background(), "org:ada"), contracts.StartRunRequest{AgentID: "lead", AgentVersion: "2.0.0", Input: json.RawMessage(`{}`), Limits: openLimits()})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(i) * 500 * time.Microsecond)
		accepted := c.Cancel(context.Background(), run.ID) == nil
		done := waitRun(t, mem, run.ID)
		if accepted != (done.State == contracts.StateCancelled) {
			t.Fatalf("after %d: accepted=%v state=%s", i, accepted, done.State)
		}
		outcomes[done.State]++
	}
	if outcomes[contracts.StateCancelled] == 0 || outcomes[contracts.StateSucceeded] == 0 {
		t.Fatalf("one side of the race never ran: %v", outcomes)
	}
}

// A run that only answers does not depend on any tool server.
func TestTextOnlyRunsSkipToolServers(t *testing.T) {
	client, err := NewClient("http://127.0.0.1:1", "x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if down, err := client.toolServers(context.Background(), "ses", map[string]bool{}); err != nil || down != nil {
		t.Fatalf("%v %v", down, err)
	}
}
