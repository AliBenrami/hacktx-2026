package contracts

import "encoding/json"

type StartRunRequest struct {
	AgentID      string `json:"agent_id"`
	AgentVersion string `json:"agent_version"`
	// ModelID is an optional per-run OpenRouter model override. When empty,
	// the service default (OPENCODE_MODEL) applies. When set it must pass
	// ValidModelID; unknown providers fail at the provider, not the gateway.
	ModelID string          `json:"model_id,omitempty"`
	Input   json.RawMessage `json:"input"`
	Limits  Limits          `json:"limits"`
	// Populated by the authenticated application proxy, never by model text.
	ProjectID     string           `json:"project_id,omitempty"`
	ActorID       string           `json:"actor_id,omitempty"`
	SharedContext []ContextSnippet `json:"shared_context,omitempty"`
}

type ContextSnippet struct {
	ID      string `json:"id"`
	AgentID string `json:"agent_id"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Body    string `json:"body"`
}

type StartRunResponse struct {
	RunID string `json:"run_id"`
	State State  `json:"state"`
}

type RunResponse struct {
	Run Run `json:"run"`
	// PendingApprovals are tool calls the run is holding for a person.
	PendingApprovals []RunApproval `json:"pending_approvals,omitempty"`
	// CanDecide is true when the caller may answer them.
	CanDecide bool `json:"can_decide,omitempty"`
}

type RunsResponse struct {
	Runs []Run `json:"runs"`
	// PendingApprovals are held tool calls, across these runs, that the caller
	// may answer.
	PendingApprovals []RunApproval `json:"pending_approvals,omitempty"`
}

// ModelOption is a model a run or an agent definition may name.
type ModelOption struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Tools bool   `json:"tools"`
}

type ModelsResponse struct {
	Models []ModelOption `json:"models"`
	// Default is used when neither the run nor the agent names a model.
	Default string `json:"default"`
}

type EventsResponse struct {
	RunID  string     `json:"run_id"`
	Events []RunEvent `json:"events"`
}

type AgentsResponse struct {
	Agents []AgentSummary `json:"agents"`
}

type AgentSummary struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Name    string `json:"name"`
}

type ErrorResponse struct {
	Error RunError `json:"error"`
}
