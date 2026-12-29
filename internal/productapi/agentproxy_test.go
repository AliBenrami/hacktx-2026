package productapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/khangdoan514/hacktx-2026/internal/platform"
)

func TestAgentProxyRequiresBearer(t *testing.T) {
	server := &Server{Config: platform.Config{Environment: "test", AgentAPIURL: "http://127.0.0.1:9"}}
	rec := httptest.NewRecorder()
	server.proxyAgent(rec, httptest.NewRequest(http.MethodGet, "/agent-api/agents", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestAgentUpstreamPath(t *testing.T) {
	if got := agentUpstreamPath("/agent-api/definitions"); got != "/v1/definitions" {
		t.Fatal(got)
	}
	if got := agentUpstreamPath("/agent-api/approvals/abc/decision"); got != "/v1/approvals/abc/decision" {
		t.Fatal(got)
	}
}

func TestStampEmployeeReplacesClientIdentity(t *testing.T) {
	t.Setenv("NMC3_INTERNAL_TOKEN", "local-internal")
	req := httptest.NewRequest(http.MethodPost, "/agent-api/definitions/publish", nil)
	req.Header.Set("Authorization", "Bearer client-token")
	req.Header.Set(platform.ActorHeader, "local")
	req.Header.Set(platform.UserHeader, "someone-else")
	stampEmployee(req, platform.Actor{
		ID: "20000000-0000-4000-8000-000000000002", Email: "bao.ai@nmc2.test",
		OrgID: platform.OrgID, Roles: []string{"ai_engineer"},
	})
	if req.Header.Get("Authorization") != "" || req.Header.Get(platform.ActorHeader) != "bao.ai@nmc2.test" {
		t.Fatalf("headers %v", req.Header)
	}
	if req.Header.Get(platform.UserHeader) != "20000000-0000-4000-8000-000000000002" || req.Header.Get(platform.InternalHeader) != "local-internal" {
		t.Fatalf("identity headers %v", req.Header)
	}
	if req.Header.Get(platform.RolesHeader) != "ai_engineer" || req.Header.Get(platform.TenantHeader) != platform.OrgID {
		t.Fatalf("role headers %v", req.Header)
	}
}

func TestAllowAgentUsesEmployeeRoles(t *testing.T) {
	requester := platform.Actor{Roles: []string{"requester"}}
	engineer := platform.Actor{Roles: []string{"ai_engineer"}}
	approver := platform.Actor{Roles: []string{"release_approver"}}
	if err := allowAgent(requester, http.MethodGet, "/agent-api/agents", ""); err != nil {
		t.Fatal(err)
	}
	if err := allowAgent(requester, http.MethodPost, "/agent-api/agent-runs", "partner-analytics"); err == nil {
		t.Fatal("requester started a run")
	}
	if err := allowAgent(requester, http.MethodGet, "/agent-api/threads", ""); err != nil {
		t.Fatal("requester cannot read threads")
	}
	if err := allowAgent(requester, http.MethodPost, "/agent-api/threads/thread-id/messages", ""); err != nil {
		t.Fatal("requester cannot send a thread message")
	}
	for _, path := range []string{"/agent-api/tool-packs/gdrive/oauth/start", "/agent-api/tool-packs/gdrive/disconnect", "/agent-api/tool-packs/gdrive/test", "/agent-api/tool-packs/github/connect"} {
		if err := allowAgent(requester, http.MethodPost, path, ""); err != nil {
			t.Fatalf("requester cannot manage personal connection %s: %v", path, err)
		}
	}
	if err := allowAgent(engineer, http.MethodGet, "/agent-api/threads", ""); err != nil {
		t.Fatal(err)
	}
	if err := allowAgent(engineer, http.MethodPost, "/agent-api/threads/thread-id/messages", ""); err != nil {
		t.Fatal(err)
	}
	if err := allowAgent(engineer, http.MethodPost, "/agent-api/agent-runs", "vendor-orchestrator"); err != nil {
		t.Fatal(err)
	}
	if err := allowAgent(engineer, http.MethodPost, "/agent-api/approvals/one/decision", ""); err == nil {
		t.Fatal("engineer decided an approval")
	}
	if err := allowAgent(approver, http.MethodPost, "/agent-api/approvals/one/decision", ""); err != nil {
		t.Fatal(err)
	}
	analyst := platform.Actor{Roles: []string{"analyst"}}
	if err := allowAgent(analyst, http.MethodPost, "/agent-api/agent-runs", "partner-analytics"); err != nil {
		t.Fatal(err)
	}
	if err := allowAgent(analyst, http.MethodPost, "/agent-api/agent-runs", "internal-analytics"); err != nil {
		t.Fatal(err)
	}
	if err := allowAgent(analyst, http.MethodPost, "/agent-api/agent-runs", "vendor-orchestrator"); err == nil {
		t.Fatal("analyst started a vendor run")
	}
	if err := allowAgent(analyst, http.MethodPost, "/agent-api/approvals/one/decision", ""); err == nil {
		t.Fatal("analyst decided an approval")
	}
	for _, path := range []string{"/agent-api/agent-runs/one/approvals/two", "/agent-api/agent-runs/one/cancel"} {
		if err := allowAgent(analyst, http.MethodPost, path, ""); err != nil {
			t.Fatalf("%s must reach the agent service, which checks the owner: %v", path, err)
		}
	}
}

// A client may name any header in Connection, and the proxy then drops it.
func TestProxyKeepsTheEmployeeItStamped(t *testing.T) {
	var got http.Header
	var path string
	agent := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got, path = r.Header, r.URL.Path }))
	defer agent.Close()
	upstream, _ := url.Parse(agent.URL)
	req := httptest.NewRequest(http.MethodGet, "/agent-api/agent-runs", nil)
	req.Header.Set("Connection", "X-NMC3-User, X-NMC3-Tenant, X-NMC3-Roles")
	req.Header.Set(platform.UserHeader, "someone-else")
	req.Header.Set(platform.WorkerHeader, "1")
	agentProxy(upstream, platform.Actor{ID: "ada", OrgID: "org", Roles: []string{"requester"}}).ServeHTTP(httptest.NewRecorder(), req)
	if path != "/v1/agent-runs" || got.Get(platform.UserHeader) != "ada" || got.Get(platform.TenantHeader) != "org" || got.Get(platform.RolesHeader) != "requester" || got.Get(platform.WorkerHeader) != "" {
		t.Fatalf("%s %v", path, got)
	}
}

func TestRunStartForwardsOnlyWhatWasChecked(t *testing.T) {
	data, err := (&Server{}).prepareAgentRunPayload(context.Background(), []byte(`{"Agent_ID":"vendor-orchestrator","agent_id":"partner-analytics","ACTOR_ID":"someone-else","Shared_Context":[{"title":"x"}],"extra":1,"input":{}}`), platform.Actor{ID: "ada"})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); got != `{"agent_id":"partner-analytics","agent_version":"","input":{}}` {
		t.Fatal(got)
	}
}
