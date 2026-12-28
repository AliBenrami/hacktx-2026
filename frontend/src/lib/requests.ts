// Capability requests: someone asks for an agent, intake accepts it, an
// engineer specifies and builds it, and a second person approves it.

import { flowFromStages, slug, type Flow } from "@/lib/builder";
import { nmc } from "@/product/nmc3/client";

export type RequestRow = { id: string; title: string; outcome: string; state: string; version: number; requester_id: string };
export type SpecDocument = {
  purpose?: string; instructions?: string; tools?: string[];
  model_policy?: { default_model?: string }; budget?: { usd?: number }; evaluations?: { criteria?: string };
};
export type Detail = {
  request: RequestRow;
  clarifications: { id: string; question: string; answer: string | null }[];
  specification: { id?: string; state?: string; version?: number; material_revision?: number; document?: SpecDocument };
  handovers: { id: string; state: string; version: number }[];
  resources: { id: string; kind: string; requested_amount: number | null; approved_amount: number | null; usage_amount: number | null; unit: string }[];
  approvals: { id: string; state: string; version: number; reviewer_id: string }[];
  catalog: { id: string; state: string; version: number } | null;
};
export type Member = { user_id: string; display_name: string; roles: string[] };

export const loadRequest = (id: string) => nmc<Detail>(`/api/v1/requests/${encodeURIComponent(id)}`);
export const loadMembers = async () => (await nmc<{ items: Member[] }>("/api/v1/members")).items;

/** `in_review` → `In review`. */
export const stateLabel = (state: string) => state[0].toUpperCase() + state.slice(1).replace(/_/g, " ");
export const stateTone = (state: string) =>
  state === "fulfilled" || state === "approved" || state === "published" ? "ok"
    : state === "rejected" || state === "cancelled" ? "err"
      : state === "needs_information" || state === "changes_requested" ? "warn" : "accent";

export type SpecForm = { purpose: string; instructions: string; tools: string[]; model: string; usd: string; criteria: string };

export function specForm(request: RequestRow, doc?: SpecDocument): SpecForm {
  return {
    purpose: doc?.purpose ?? request.outcome, instructions: doc?.instructions ?? "", tools: Array.isArray(doc?.tools) ? doc.tools : [],
    model: doc?.model_policy?.default_model ?? "", usd: String(doc?.budget?.usd ?? 1), criteria: doc?.evaluations?.criteria ?? "",
  };
}

/** The keys follow the specification contract; ones this form does not ask about stay empty. */
export function specDocument(request: RequestRow, f: SpecForm, writesOutside: boolean) {
  return {
    identity: slug(request.title), purpose: f.purpose.trim(), interface: { kind: "task" }, instructions: f.instructions.trim(),
    model_policy: f.model ? { default_model: f.model } : {}, tools: [...f.tools].sort(), context: {}, resources: {},
    budget: { usd: Number(f.usd) || 0 }, guardrails: { approve_writes: true }, evaluations: { criteria: f.criteria.trim() },
    operations: { handover: true }, output_action_types: writesOutside ? ["report", "write"] : ["report"],
  };
}

/** A one-step agent filled in from what the request and its specification say. */
export async function flowFromRequest(id: string): Promise<Flow> {
  const { request, specification } = await loadRequest(id);
  const form = specForm(request, specification.document);
  const flow = flowFromStages([["custom"]], request.title);
  return {
    ...flow,
    nodes: flow.nodes.map((n) => (n.kind === "step" ? { ...n, name: request.title, instructions: form.instructions || form.purpose, tools: form.tools, model: form.model } : n)),
  };
}
