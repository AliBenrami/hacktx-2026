package opencode

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
}

const (
	leadLaunch = `{"id":"m2","type":"assistant","content":[{"type":"tool","id":"call_1","name":"subagent","state":{"status":"completed","input":{"agent":"writer"},"metadata":{"sessionID":"ses-child","status":"running"}}}]}`
	leadIdle   = `{"id":"i1","type":"idle","outcome":"succeeded"}`
	report     = `{"id":"s1","type":"synthetic","metadata":{"source":"subagent","childID":"ses-child","state":"completed"},"text":"<background-result/>"}`
	answer     = `{"id":"m3","type":"assistant","content":[{"type":"text","text":"{\"ok\":true}"}]}`
	lastIdle   = `{"id":"i2","type":"idle","outcome":"succeeded"}`
)

func (b *teamBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	data := func(s string) { _, _ = w.Write([]byte(`{"data":` + s + `}`)) }
	path := strings.TrimPrefix(r.URL.Path, "/api/session")
	switch {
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
	previous := budgetPollInterval
	budgetPollInterval = 5 * time.Millisecond
	t.Cleanup(func() { budgetPollInterval = previous })
	tools := t.TempDir()
	t.Setenv("NMC3_TOOLS_DIR", tools)
	if err := toolpacks.NewStore(tools).ForOwner("org:ada").Put("github", toolpacks.Credential{Kind: "token", AccessToken: "x"}); err != nil {
		t.Fatal(err)
	}
	backend := &teamBackend{}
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
	run, err := c.Start(toolpacks.WithOwner(context.Background(), "org:ada"), contracts.StartRunRequest{AgentID: "lead", AgentVersion: "2.0.0", Input: json.RawMessage(`{}`), Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	return c, mem, backend, run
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
	c, mem, backend, run := startTeam(t, openLimits())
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
	c, _, _, _ := startTeam(t, openLimits())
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
