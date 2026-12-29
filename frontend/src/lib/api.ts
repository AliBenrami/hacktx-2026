import { readToken } from "@/product/api";

export type RunState = "PENDING" | "RUNNING" | "SUCCEEDED" | "FAILED" | "CANCELLED";
export interface RunError { code: string; message: string }
export interface Invocation {
  id: string; parent_id: string | null; agent_id: string; agent_version: string;
  depth: number; state: RunState; input?: unknown; output?: unknown; error?: RunError;
  started_at?: string; finished_at?: string;
}
export interface AgentRun {
  id: string; state: RunState; agent_id: string; agent_version: string;
  model_id?: string;
  input: unknown; output?: unknown; error?: RunError; invocations: Invocation[];
  usage: { input_tokens: number; output_tokens: number; cost_usd: number };
  tool_invocations: { id: string; agent_invocation_id: string; tool_id: string; tool_version: string;
    output?: unknown; error?: RunError; started_at?: string; finished_at?: string }[];
  created_at: string; updated_at: string;
}
/** A tool call the run is holding until someone answers it. */
export interface RunApproval { id: string; run_id: string; agent_id: string; tool_id: string; input?: unknown; requested_at: string }
export interface RunEvent {
  sequence: number; run_id: string; invocation_id?: string; type: string;
  timestamp: string; data?: unknown;
}
export interface StartRequest {
  agent_id: string; agent_version: string; model_id?: string; input: unknown;
  limits: { max_delegations: number; max_concurrent_agents: number; max_tool_calls: number;
    max_model_turns: number; max_tokens: number; max_cost_usd: number; timeout_seconds: number };
}

export class AgentRequestError extends Error {
  status: number;
  constructor(message: string, status: number) {
    super(message);
    this.status = status;
  }
}

export async function agentRequest<T>(path: string, init?: RequestInit): Promise<T> {
  const headers = new Headers(init?.headers);
  const token = readToken();
  if (token) headers.set("Authorization", `Bearer ${token}`);
  const response = await fetch(`/agent-api${path}`, { cache: "no-store", ...init, headers });
  const body = await response.json().catch(() => null);
  if (!response.ok) {
    throw new AgentRequestError(body?.error?.message ?? body?.message ?? `Agent API failed (${response.status})`, response.status);
  }
  return body as T;
}
export const agentApi = {
  start: (request: StartRequest) => agentRequest<{ run_id: string; state: RunState }>("/agent-runs", {
    method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(request),
  }),
  run: (id: string) => agentRequest<{ run: AgentRun; pending_approvals?: RunApproval[]; can_decide?: boolean }>(`/agent-runs/${encodeURIComponent(id)}`),
  events: (id: string, after = 0) => agentRequest<{ run_id: string; events: RunEvent[] }>(`/agent-runs/${encodeURIComponent(id)}/events?after=${after}`),
  agents: () => agentRequest<{ agents: { id: string; version: string; name: string }[] }>("/agents"),
  /** `pending_approvals` holds only the calls the signed-in person may answer. */
  list: () => agentRequest<{ runs: AgentRun[]; pending_approvals?: RunApproval[] }>("/agent-runs"),
  decide: (run: string, approval: string, decision: "approve" | "reject") => agentRequest<{ id: string }>(
    `/agent-runs/${encodeURIComponent(run)}/approvals/${encodeURIComponent(approval)}`,
    { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ decision }) },
  ),
  cancel: (id: string) => agentRequest<{ status: string }>(`/agent-runs/${encodeURIComponent(id)}/cancel`, { method: "POST" }),
};
