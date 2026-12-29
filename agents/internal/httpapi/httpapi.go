package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/khangdoan514/hacktx-2026/agents/internal/contracts"
	"github.com/khangdoan514/hacktx-2026/internal/platform"
)

// New returns the versioned agent API. The coordinator owns execution; this
// handler only validates the wire request and exposes persisted inspection data.
func New(coordinator contracts.Coordinator, runs contracts.RunStore, events contracts.EventSink, definitions []contracts.AgentDefinition, sources ...contracts.DefinitionSource) http.Handler {
	h := &handler{coordinator: coordinator, runs: runs, events: events, agents: make(map[string]contracts.AgentDefinition)}
	if len(sources) > 0 {
		h.source = sources[0]
	}
	for _, d := range definitions {
		h.agents[d.ID+"@"+d.Version] = d
	}
	return h
}

type handler struct {
	coordinator contracts.Coordinator
	runs        contracts.RunStore
	events      contracts.EventSink
	agents      map[string]contracts.AgentDefinition
	source      contracts.DefinitionSource
}

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.URL.Path == "/v1/agents" && r.Method == http.MethodGet {
		h.listAgents(w, r)
		return
	}
	if r.URL.Path == "/v1/models" && r.Method == http.MethodGet {
		h.listModels(w, r)
		return
	}
	if r.URL.Path == "/v1/agent-runs" && r.Method == http.MethodPost {
		h.start(w, r)
		return
	}
	if r.URL.Path == "/v1/agent-runs" && r.Method == http.MethodGet {
		h.listRuns(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/agent-runs/") && strings.HasSuffix(r.URL.Path, "/cancel") && r.Method == http.MethodPost {
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/agent-runs/"), "/cancel")
		if id != "" && !strings.Contains(id, "/") {
			h.cancel(w, r, id)
			return
		}
	}
	if parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/agent-runs/"), "/"); len(parts) == 3 && parts[0] != "" && parts[1] == "approvals" && parts[2] != "" && r.Method == http.MethodPost {
		h.decide(w, r, parts[0], parts[2])
		return
	}
	if strings.HasPrefix(r.URL.Path, "/v1/agent-runs/") && r.Method == http.MethodGet {
		tail := strings.TrimPrefix(r.URL.Path, "/v1/agent-runs/")
		if strings.HasSuffix(tail, "/events") {
			id := strings.TrimSuffix(tail, "/events")
			if id != "" && !strings.Contains(id, "/") {
				h.listEvents(w, r, id)
				return
			}
		} else if tail != "" && !strings.Contains(tail, "/") {
			h.getRun(w, r, tail)
			return
		}
	}
	if r.URL.Path == "/v1/agents" || r.URL.Path == "/v1/agent-runs" || strings.HasPrefix(r.URL.Path, "/v1/agent-runs/") {
		writeError(w, http.StatusMethodNotAllowed, contracts.ErrInvalidInput, "method not allowed")
		return
	}
	writeError(w, http.StatusNotFound, contracts.ErrNotFound, "endpoint not found")
}

func (h *handler) cancel(w http.ResponseWriter, r *http.Request, id string) {
	type canceller interface {
		Cancel(ctx context.Context, runID string) error
	}
	c, ok := h.coordinator.(canceller)
	if !ok {
		writeError(w, http.StatusMethodNotAllowed, contracts.ErrInvalidInput, "method not allowed")
		return
	}
	run, ok := h.visibleRun(w, r, id)
	if !ok {
		return
	}
	if !viewerOf(r).cancels(run) {
		writeError(w, http.StatusForbidden, contracts.ErrToolNotAllowed, "only the person who started this run, an operator or an administrator can cancel it")
		return
	}
	if err := c.Cancel(r.Context(), id); err != nil {
		writeRunError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "cancel_requested"})
}

func (h *handler) start(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var req contracts.StartRunRequest
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, contracts.ErrInvalidInput, "invalid request JSON")
		return
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		writeError(w, http.StatusBadRequest, contracts.ErrInvalidInput, "request must contain one JSON object")
		return
	}
	if req.AgentID == "" || req.AgentVersion == "" || len(req.Input) == 0 || !json.Valid(req.Input) || !positiveLimits(req.Limits) {
		writeError(w, http.StatusBadRequest, contracts.ErrInvalidInput, "invalid run request")
		return
	}
	if req.ModelID != "" && !contracts.ValidModelID(req.ModelID) {
		writeError(w, http.StatusBadRequest, contracts.ErrInvalidInput, "invalid model ID")
		return
	}
	agents, err := h.definitions(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, contracts.ErrInternal, "published agents could not be loaded")
		return
	}
	if _, ok := agents[req.AgentID+"@"+req.AgentVersion]; !ok {
		writeError(w, http.StatusNotFound, contracts.ErrNotFound, "agent version not found")
		return
	}
	run, err := h.coordinator.Start(r.Context(), req)
	if err != nil {
		writeRunError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, contracts.StartRunResponse{RunID: run.ID, State: run.State})
}

func positiveLimits(l contracts.Limits) bool {
	return l.MaxDelegations > 0 && l.MaxConcurrentAgents > 0 && l.MaxToolCalls > 0 && l.MaxModelTurns > 0 && l.MaxTokens > 0 && l.MaxCostUSD > 0 && !math.IsNaN(l.MaxCostUSD) && !math.IsInf(l.MaxCostUSD, 0) && l.TimeoutSeconds > 0
}

func (h *handler) listRuns(w http.ResponseWriter, r *http.Request) {
	type lister interface {
		ListRuns(ctx context.Context, filter contracts.RunFilter) ([]contracts.Run, error)
	}
	store, ok := h.runs.(lister)
	if !ok {
		writeJSON(w, http.StatusOK, contracts.RunsResponse{Runs: []contracts.Run{}})
		return
	}
	runs, err := store.ListRuns(r.Context(), viewerOf(r).filter())
	if err != nil {
		writeRunError(w, err)
		return
	}
	if runs == nil {
		runs = []contracts.Run{}
	}
	out := contracts.RunsResponse{Runs: runs}
	if a, ok := h.coordinator.(approver); ok {
		for _, run := range runs {
			if viewerOf(r).decides(run) {
				out.PendingApprovals = append(out.PendingApprovals, a.Approvals(run.ID)...)
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// listModels reports what the execution backend can call right now.
func (h *handler) listModels(w http.ResponseWriter, r *http.Request) {
	type modeler interface {
		Models(ctx context.Context) (contracts.ModelsResponse, error)
	}
	c, ok := h.coordinator.(modeler)
	if !ok {
		writeError(w, http.StatusNotFound, contracts.ErrNotFound, "endpoint not found")
		return
	}
	out, err := c.Models(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, contracts.ErrInternal, "the model list could not be loaded")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) getRun(w http.ResponseWriter, r *http.Request, id string) {
	run, ok := h.visibleRun(w, r, id)
	if !ok {
		return
	}
	if run.Invocations == nil {
		run.Invocations = []contracts.AgentInvocation{}
	}
	if run.ToolInvocations == nil {
		run.ToolInvocations = []contracts.ToolInvocation{}
	}
	writeJSON(w, http.StatusOK, h.detail(r, run))
}

// approver is the part of the coordinator that holds tool calls for a person.
type approver interface {
	Approvals(runID string) []contracts.RunApproval
	DecideApproval(ctx context.Context, runID, approvalID, actor string, approve bool) error
}

func (h *handler) detail(r *http.Request, run contracts.Run) contracts.RunResponse {
	out := contracts.RunResponse{Run: run, PendingApprovals: []contracts.RunApproval{}}
	if a, ok := h.coordinator.(approver); ok {
		out.PendingApprovals = a.Approvals(run.ID)
	}
	out.CanDecide = viewerOf(r).decides(run)
	return out
}

// decide answers a tool call the run is holding. The call acts through the
// connected accounts of whoever started the run, so only that person or an
// administrator may approve it.
func (h *handler) decide(w http.ResponseWriter, r *http.Request, runID, approvalID string) {
	a, ok := h.coordinator.(approver)
	if !ok {
		writeError(w, http.StatusNotFound, contracts.ErrNotFound, "endpoint not found")
		return
	}
	run, ok := h.visibleRun(w, r, runID)
	if !ok {
		return
	}
	who := viewerOf(r)
	if !who.decides(run) {
		writeError(w, http.StatusForbidden, contracts.ErrToolNotAllowed, "only the person who started this run or an administrator can decide")
		return
	}
	var body struct {
		Decision string `json:"decision"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || (body.Decision != "approve" && body.Decision != "reject") {
		writeError(w, http.StatusBadRequest, contracts.ErrInvalidInput, "decision must be approve or reject")
		return
	}
	if err := a.DecideApproval(r.Context(), runID, approvalID, who.user, body.Decision == "approve"); err != nil {
		writeRunError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": approvalID, "decision": body.Decision})
}

// viewer is the employee cmd/api forwarded. A request without one comes from
// the application's own workers, which already hold the internal token.
type viewer struct {
	user, tenant string
	roles        map[string]bool
}

func viewerOf(r *http.Request) viewer {
	v := viewer{user: r.Header.Get(platform.UserHeader), tenant: r.Header.Get(platform.TenantHeader), roles: map[string]bool{}}
	for _, role := range strings.Split(r.Header.Get(platform.RolesHeader), ",") {
		v.roles[strings.TrimSpace(role)] = true
	}
	return v
}

// oversees is true for roles whose job covers other people's runs. A run can
// hold text from its owner's connected accounts, so everyone else sees theirs.
func (v viewer) oversees() bool {
	return v.roles["administrator"] || v.roles["operator"] || v.roles["auditor"] || v.roles["security_reviewer"]
}

func (v viewer) filter() contracts.RunFilter {
	f := contracts.RunFilter{TenantID: v.tenant, ActorID: v.user, Limit: 40}
	if v.oversees() {
		f.ActorID = ""
	}
	return f
}

func (v viewer) sees(run contracts.Run) bool {
	if v.user == "" {
		return true
	}
	if v.oversees() {
		return run.TenantID == "" || run.TenantID == v.tenant
	}
	return run.ActorID == v.user && run.TenantID == v.tenant
}

func (v viewer) decides(run contracts.Run) bool {
	return v.user != "" && run.TenantID == v.tenant && v.sees(run) && (run.ActorID == v.user || v.roles["administrator"])
}

func (v viewer) cancels(run contracts.Run) bool {
	return v.user == "" || run.ActorID == v.user || v.roles["administrator"] || v.roles["operator"]
}

// visibleRun loads a run the caller may see. Someone else's run looks missing.
func (h *handler) visibleRun(w http.ResponseWriter, r *http.Request, id string) (contracts.Run, bool) {
	run, err := h.runs.Get(r.Context(), id)
	if err == nil && !viewerOf(r).sees(run) {
		err = &contracts.RunError{Code: contracts.ErrNotFound, Message: "run not found"}
	}
	if err != nil {
		writeRunError(w, err)
		return contracts.Run{}, false
	}
	return run, true
}

func (h *handler) listEvents(w http.ResponseWriter, r *http.Request, id string) {
	after := uint64(0)
	if vals, ok := r.URL.Query()["after"]; ok {
		if len(vals) != 1 || vals[0] == "" {
			writeError(w, http.StatusBadRequest, contracts.ErrInvalidInput, "invalid event cursor")
			return
		}
		n, err := strconv.ParseUint(vals[0], 10, 64)
		if err != nil || n > math.MaxInt64 {
			writeError(w, http.StatusBadRequest, contracts.ErrInvalidInput, "invalid event cursor")
			return
		}
		after = n
	}
	if _, ok := h.visibleRun(w, r, id); !ok {
		return
	}
	events, err := h.events.List(r.Context(), id, after)
	if err != nil {
		writeRunError(w, err)
		return
	}
	if events == nil {
		events = []contracts.RunEvent{}
	}
	writeJSON(w, http.StatusOK, contracts.EventsResponse{RunID: id, Events: events})
}

func (h *handler) definitions(ctx context.Context) (map[string]contracts.AgentDefinition, error) {
	if h.source == nil {
		return h.agents, nil
	}
	published, err := h.source(ctx)
	if err != nil {
		return nil, err
	}
	agents := make(map[string]contracts.AgentDefinition, len(published))
	for _, definition := range published {
		agents[definition.ID+"@"+definition.Version] = definition
	}
	return agents, nil
}

func (h *handler) listAgents(w http.ResponseWriter, r *http.Request) {
	definitions, err := h.definitions(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, contracts.ErrInternal, "published agents could not be loaded")
		return
	}
	agents := make([]contracts.AgentSummary, 0, len(definitions))
	for _, d := range definitions {
		agents = append(agents, contracts.AgentSummary{ID: d.ID, Version: d.Version, Name: d.Name})
	}
	// Stable output supports clients and tests.
	for i := 0; i < len(agents); i++ {
		for j := i + 1; j < len(agents); j++ {
			if agents[j].ID+agents[j].Version < agents[i].ID+agents[i].Version {
				agents[i], agents[j] = agents[j], agents[i]
			}
		}
	}
	writeJSON(w, http.StatusOK, contracts.AgentsResponse{Agents: agents})
}

func writeRunError(w http.ResponseWriter, err error) {
	var e *contracts.RunError
	if errors.As(err, &e) {
		status := http.StatusInternalServerError
		switch e.Code {
		case contracts.ErrInvalidInput:
			status = http.StatusBadRequest
		case contracts.ErrNotFound:
			status = http.StatusNotFound
		}
		writeError(w, status, e.Code, e.Message)
		return
	}
	writeError(w, http.StatusInternalServerError, contracts.ErrInternal, "internal server error")
}
func writeError(w http.ResponseWriter, status int, code contracts.ErrorCode, message string) {
	writeJSON(w, status, contracts.ErrorResponse{Error: contracts.RunError{Code: code, Message: message}})
}
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
