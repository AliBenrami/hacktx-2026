// The visual agent builder's model: a graph of steps between a Start and an End.
// A step with several outgoing connections starts those branches in parallel, and a
// step with several incoming connections waits for all of them. Publishing turns the
// graph into one specialist definition per step plus an orchestrator that runs the
// stages in order (see toSpecs).

import type { IconName } from "@/components/ui/Icon";
import type { Schema, Spec } from "@/components/definitions/api";
import type { AgentDef } from "@/lib/types";

export type PresetId = "researcher" | "writer" | "reviewer" | "checker" | "summarizer" | "custom";

export type Preset = {
  id: PresetId;
  label: string;
  hint: string;
  icon: IconName;
  instructions: string;
  tools: string[];
  model: string;
};

export const presets: Preset[] = [
  { id: "researcher", label: "Researcher", hint: "Finds sources and facts", icon: "compass", model: "", tools: ["tavily.search", "web.read_page"],
    instructions: "Search the web for what is relevant to the task and read the best pages. Return the key findings with the URL each came from." },
  { id: "writer", label: "Writer", hint: "Drafts from what it is given", icon: "sparkles", model: "", tools: [],
    instructions: "Write a clear draft using only the material you were given. Do not invent facts." },
  { id: "reviewer", label: "Reviewer", hint: "Checks work and flags problems", icon: "scale", model: "", tools: [],
    instructions: "Review the work you were given. List what is wrong or missing, then return a corrected version." },
  { id: "checker", label: "Fact-checker", hint: "Verifies claims against research", icon: "search", model: "", tools: ["tavily.search", "web.read_page"],
    instructions: "Check each claim against published sources. Keep the ones that hold up and say why you dropped the rest." },
  { id: "summarizer", label: "Summarizer", hint: "Condenses results", icon: "message", model: "", tools: [],
    instructions: "Summarize the material you were given in a few short points." },
  { id: "custom", label: "Custom step", hint: "Start blank and describe it", icon: "bot", model: "", tools: [],
    instructions: "" },
];

/** Budget one step gets unless its agent already had one. */
const STEP = { tokens: 60_000, usd: 1, tools: 10 };

export const presetById = (id: PresetId) => presets.find((p) => p.id === id)!;

/**
 * What an edited step or agent keeps from the definition it was loaded from, so
 * publishing adds a version to that agent instead of creating a new one.
 */
export type Source = {
  id: string;
  role: Spec["role"];
  input?: Schema;
  output?: Schema;
  delegates: string[];
  limits?: Spec["limits"];
};

export type FlowNode = {
  id: string;
  kind: "start" | "end" | "step";
  preset: PresetId;
  name: string;
  instructions: string;
  model: string;
  tools: string[];
  turns: number;
  seconds: number;
  x: number;
  y: number;
  source?: Source;
};
export type FlowEdge = { id: string; from: string; to: string };
/**
 * `version` applies to every agent in the flow. A run looks its specialists up
 * at the lead's exact version, so a team is always published as one version.
 */
export type Flow = { name: string; goal: string; version: string; nodes: FlowNode[]; edges: FlowEdge[]; source?: Source };

export const SIZE = {
  step: { w: 232, h: 76 },
  pill: { w: 124, h: 52 },
};
export const sizeOf = (n: FlowNode) => (n.kind === "step" ? SIZE.step : SIZE.pill);

let counter = 0;
export const uid = (p: string) => `${p}${Date.now().toString(36)}${(counter++).toString(36)}`;

export function blankFlow(): Flow {
  return {
    name: "", goal: "", version: "1.0.0",
    nodes: [
      { id: "start", kind: "start", preset: "custom", name: "Task", instructions: "", model: "", tools: [], turns: 0, seconds: 0, x: 40, y: 220 },
      { id: "end", kind: "end", preset: "custom", name: "Result", instructions: "", model: "", tools: [], turns: 0, seconds: 0, x: 760, y: 220 },
    ],
    edges: [],
  };
}

export function newStep(preset: PresetId, x: number, y: number): FlowNode {
  const p = presetById(preset);
  return {
    id: uid("s"), kind: "step", preset, name: p.label, instructions: p.instructions,
    model: p.model, tools: [...p.tools], turns: 12, seconds: 120, x, y,
  };
}

type TemplateStep = PresetId | { preset: PresetId; name: string; instructions: string; tools: string[] };

/** Ready-made starting points, as a list of stages; steps in one stage run in parallel. */
export const templates: { id: string; label: string; hint: string; name?: string; stages: TemplateStep[][] }[] = [
  { id: "single", label: "Single agent", hint: "One agent that handles the task directly", stages: [["custom"]] },
  { id: "research", label: "Research, write, review", hint: "Search the web, draft, then check the draft", name: "Research desk", stages: [["researcher"], ["writer"], ["reviewer"]] },
  {
    id: "issue-triage", label: "GitHub issue triage", hint: "Reads a repository's issues, then comments once you approve", name: "Issue triage",
    stages: [
      [{ preset: "researcher", name: "Issue reader", tools: ["github.list_issues", "github.get_issue", "github.search_code"],
        instructions: "Read the open issues in the repository named in the task. For each one, note what it reports, how severe it looks, and the files that seem involved." }],
      [{ preset: "writer", name: "Issue responder", tools: ["github.add_comment"],
        instructions: "Pick the most important issue from the notes you were given. Post one short comment on it that sums up the likely cause and the next step. Report the link to your comment." }],
    ],
  },
  {
    id: "error-to-ticket", label: "Sentry error to Linear", hint: "Finds the worst error and files a ticket once you approve", name: "Error triage",
    stages: [
      [{ preset: "researcher", name: "Error reader", tools: ["sentry.list_organizations", "sentry.search_issues", "sentry.get_latest_event"],
        instructions: "Find the unresolved Sentry issue that affects the most people. Return its link, its stack trace, and the most likely cause." }],
      [{ preset: "writer", name: "Ticket writer", tools: ["linear.list_teams", "linear.search_issues", "linear.create_issue"],
        instructions: "Check that Linear has no ticket for this error yet. If it has none, create one with a clear title, the cause, and the Sentry link. Report the ticket link." }],
    ],
  },
  {
    id: "pr-review", label: "Pull request review", hint: "Two reviewers in parallel, then one summary", name: "Pull request review",
    stages: [
      [{ preset: "reviewer", name: "Bug reviewer", tools: ["github.get_pull_request", "github.get_file"],
          instructions: "Read the pull request named in the task. List only real bugs, each with its file, line and the input that triggers it." },
        { preset: "checker", name: "Test reviewer", tools: ["github.get_pull_request", "github.list_checks"],
          instructions: "Read the pull request named in the task and its checks. Say which changed behavior has no test and which checks fail." }],
      ["summarizer"],
    ],
  },
];

export function flowFromStages(stages: TemplateStep[][], name = ""): Flow {
  const flow = blankFlow();
  flow.name = name;
  let prev = ["start"];
  for (const stage of stages) {
    const ids: string[] = [];
    for (const step of stage) {
      const n = newStep(typeof step === "string" ? step : step.preset, 0, 0);
      if (typeof step !== "string") Object.assign(n, { name: step.name, instructions: step.instructions, tools: [...step.tools] });
      flow.nodes.push(n);
      ids.push(n.id);
      for (const from of prev) flow.edges.push({ id: uid("e"), from, to: n.id });
    }
    prev = ids;
  }
  for (const from of prev) flow.edges.push({ id: uid("e"), from, to: "end" });
  return autoLayout(flow);
}

export const bump = (version: string) => version.replace(/(\d+)$/, (n) => String(Number(n) + 1));
const parse = (json: string): Schema | undefined => { try { return json ? JSON.parse(json) as Schema : undefined; } catch { return undefined; } };

/** Compares dotted versions number by number, so 1.0.10 is newer than 1.0.9. */
const newest = (versions: string[]) => versions.reduce((a, b) => (a.localeCompare(b, undefined, { numeric: true }) >= 0 ? a : b));

function sourceOf(a: AgentDef): Source {
  return {
    id: a.id, role: a.kind === "orchestrator" ? "orchestrator" : "specialist",
    input: parse(a.input), output: parse(a.output), delegates: a.delegates,
    limits: a.limits.turns ? {
      max_delegations: a.limits.delegations, max_concurrent_agents: a.limits.parallel, max_tool_calls: a.limits.tools,
      max_model_turns: a.limits.turns, max_tokens: a.maxTokens, max_cost_usd: a.maxCostUsd, timeout_seconds: a.limits.seconds,
    } : undefined,
  };
}

/** Builder-made orchestrators append their run plan to the goal; strip it so it is not repeated. */
const goalOf = (instructions: string) => instructions.split(/\n*Delegate to these specialists in order\./)[0].trim();

/** The run plan this builder wrote into the lead's instructions, else one delegate after another. */
function stagesIn(instructions: string, delegates: AgentDef[]): AgentDef[][] {
  const byId = new Map(delegates.map((a) => [a.id, a]));
  const groups = [...instructions.matchAll(/^\d+\. (.+?)(?: \(in parallel\))?$/gm)]
    .map((m) => m[1].split(" and ").map((id) => byId.get(id)).filter((a): a is AgentDef => !!a))
    .filter((g) => g.length);
  return groups.flat().length === delegates.length ? groups : delegates.map((a) => [a]);
}

/**
 * Turn an existing agent definition into a flow so it can be edited visually.
 * A team runs its specialists at the lead's version, so those are the ones to
 * edit; `latest` only decides which version number is free.
 */
export function flowFromAgent(def: AgentDef, latest: (id: string) => AgentDef | undefined, at: (id: string, version: string) => AgentDef | undefined): Flow {
  const flow = blankFlow();
  flow.name = def.name;
  const make = (a: AgentDef) => {
    const n = newStep("custom", 0, 0);
    Object.assign(n, { name: a.name, instructions: a.instructions, model: a.model ?? "", tools: [...a.tools], turns: a.limits.turns || 4, seconds: a.limits.seconds || 120 });
    n.source = sourceOf(a);
    flow.nodes.push(n);
    return n.id;
  };
  const delegates = def.delegates.map((id) => at(id, def.version) ?? latest(id)).filter((a): a is AgentDef => !!a);
  // An agent that delegates is edited as its steps; anything else is one step.
  const team = def.kind === "orchestrator" && delegates.length > 0;
  // Published versions are immutable, so editing starts from the next one.
  flow.version = bump(newest([def, ...(team ? def.delegates.map(latest).filter((a): a is AgentDef => !!a) : [])].map((a) => a.version)));
  if (team) {
    flow.goal = goalOf(def.instructions);
    flow.source = sourceOf(def);
  }
  const stages = team ? stagesIn(def.instructions, delegates) : [[def]];
  let prev = ["start"];
  for (const stage of stages) {
    const ids = stage.map(make);
    for (const to of ids) for (const from of prev) flow.edges.push({ id: uid("e"), from, to });
    prev = ids;
  }
  for (const from of prev) flow.edges.push({ id: uid("e"), from, to: "end" });
  return autoLayout(flow);
}

const succ = (f: Flow, id: string) => f.edges.filter((e) => e.from === id).map((e) => e.to);
const pred = (f: Flow, id: string) => f.edges.filter((e) => e.to === id).map((e) => e.from);

function reach(f: Flow, from: string, next: (f: Flow, id: string) => string[]) {
  const seen = new Set<string>([from]);
  const stack = [from];
  while (stack.length) for (const n of next(f, stack.pop()!)) if (!seen.has(n)) { seen.add(n); stack.push(n); }
  return seen;
}

/** Longest distance from Start, so every step lands after everything it waits for. */
export function levels(f: Flow): Map<string, number> {
  const memo = new Map<string, number>();
  const go = (id: string, trail: Set<string>): number => {
    if (id === "start") return 0;
    if (memo.has(id)) return memo.get(id)!;
    if (trail.has(id)) return 0;
    trail.add(id);
    const ps = pred(f, id);
    const v = ps.length ? 1 + Math.max(...ps.map((p) => go(p, trail))) : 1;
    trail.delete(id);
    memo.set(id, v);
    return v;
  };
  for (const n of f.nodes) go(n.id, new Set());
  return memo;
}

/** Connected steps grouped by stage. Steps in one group run in parallel. */
export function stagesOf(f: Flow): FlowNode[][] {
  const ok = connectedSteps(f);
  const lv = levels(f);
  const groups = new Map<number, FlowNode[]>();
  for (const n of f.nodes) {
    if (n.kind !== "step" || !ok.has(n.id)) continue;
    const l = lv.get(n.id) ?? 1;
    groups.set(l, [...(groups.get(l) ?? []), n]);
  }
  return [...groups.keys()].sort((a, b) => a - b).map((k) => groups.get(k)!);
}

/** Steps that can be reached from Start and can reach End. */
export function connectedSteps(f: Flow): Set<string> {
  const fwd = reach(f, "start", succ);
  const back = reach(f, "end", pred);
  return new Set(f.nodes.filter((n) => n.kind === "step" && fwd.has(n.id) && back.has(n.id)).map((n) => n.id));
}

export function wouldCycle(f: Flow, from: string, to: string) {
  return reach(f, to, succ).has(from);
}

export function canConnect(f: Flow, from: string, to: string): string | null {
  if (from === to) return "A step cannot connect to itself.";
  if (to === "start") return "Nothing can feed into Start.";
  if (from === "end") return "Nothing can follow Result.";
  if (f.edges.some((e) => e.from === from && e.to === to)) return "Those are already connected.";
  if (wouldCycle(f, from, to)) return "That would make a loop.";
  return null;
}

export function autoLayout(f: Flow): Flow {
  const lv = levels(f);
  const stepMax = Math.max(0, ...f.nodes.filter((n) => n.kind === "step").map((n) => lv.get(n.id) ?? 1));
  const col = (n: FlowNode) => (n.kind === "start" ? 0 : n.kind === "end" ? stepMax + 1 : lv.get(n.id) ?? 1);
  const cols = new Map<number, FlowNode[]>();
  for (const n of f.nodes) cols.set(col(n), [...(cols.get(col(n)) ?? []), n]);
  const tallest = Math.max(...[...cols.values()].map((c) => c.length));
  const H = Math.max(440, tallest * 112 + 80);
  const nodes = f.nodes.map((n) => {
    const group = cols.get(col(n))!;
    const i = group.indexOf(n);
    const size = sizeOf(n);
    const slot = 112;
    const top = H / 2 - (group.length * slot) / 2 + slot / 2;
    return { ...n, x: 40 + col(n) * 270, y: Math.round(top + i * slot - size.h / 2) };
  });
  return { ...f, nodes };
}

export function canvasSize(f: Flow) {
  const w = Math.max(900, ...f.nodes.map((n) => n.x + sizeOf(n).w + 80));
  const h = Math.max(480, ...f.nodes.map((n) => n.y + sizeOf(n).h + 80));
  return { w, h };
}

export function problems(f: Flow): string[] {
  const out: string[] = [];
  if (!f.name.trim()) out.push("Give the agent a name.");
  const steps = f.nodes.filter((n) => n.kind === "step");
  if (steps.length === 0) out.push("Add at least one step.");
  const ok = connectedSteps(f);
  const loose = steps.filter((n) => !ok.has(n.id));
  if (steps.length && loose.length) out.push(`${loose.map((n) => n.name || "A step").join(", ")} ${loose.length > 1 ? "are" : "is"} not connected from Start to Result.`);
  for (const n of steps) if (ok.has(n.id) && !n.instructions.trim()) out.push(`${n.name || "A step"} needs instructions.`);
  if (steps.length && !f.edges.some((e) => e.to === "end")) out.push("Connect a step to Result.");
  return out;
}

export const slug = (s: string) => s.toLowerCase().trim().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "") || "agent";

type Known = { id: string; name: string };

/** First of `make(0)`, `make(1)`, … that is not taken; it is then taken. */
function free(taken: Set<string>, make: (i: number) => string) {
  let i = 0;
  while (taken.has(make(i))) i++;
  taken.add(make(i));
  return make(i);
}

/**
 * One specialist per connected step, plus an orchestrator when there is more
 * than one. `known` is every published agent: a new agent gets an id and a name
 * none of them has, because the registry keeps both unique.
 */
export function toSpecs(f: Flow, known: Known[] = []): Spec[] {
  const stages = stagesOf(f);
  const steps = stages.flat();
  const version = f.version.trim() || "1.0.0";
  // An edited orchestrator stays one, even when it is down to a single step.
  const single = steps.length === 1 && !f.source;
  const mine = new Set([f.source, ...steps.map((n) => n.source)].flatMap((x) => (x ? [x.id] : [])));
  const ids = new Set([...known.map((a) => a.id), ...mine]);
  const names = new Set(known.filter((a) => !mine.has(a.id)).map((a) => a.name));
  const numbered = (text: string, sep: string) => (i: number) => (i ? `${text}${sep}${i + 1}` : text);

  const base = f.source?.id ?? (single ? steps[0].source?.id : undefined) ?? free(ids, numbered(slug(f.name), "-"));
  const title = free(names, numbered(f.name.trim(), " "));
  const idOf = new Map(steps.map((n) => [n.id, single ? base : n.source?.id ?? free(ids, numbered(`${base}-${slug(n.name)}`, "-"))]));
  const nameOf = (n: FlowNode) => {
    const name = n.name.trim() || "Step";
    return free(names, (i) => (i === 0 ? name : i === 1 ? `${name} (${title})` : `${name} (${title}) ${i}`));
  };
  const schema = (key: string) => ({ type: "object", additionalProperties: false, properties: { [key]: { type: "string" } }, required: [key] });
  const specialist = (n: FlowNode): Spec => {
    const src = n.source;
    // An edited agent keeps its schemas, delegates and budgets; only what the form edits changes.
    // The definition API needs positive caps even where the allowlists are empty.
    const limits = src?.limits ?? { max_delegations: 1, max_concurrent_agents: 1, max_tool_calls: 1, max_model_turns: 1, max_tokens: STEP.tokens, max_cost_usd: STEP.usd, timeout_seconds: 1 };
    return {
      id: idOf.get(n.id)!, version, name: single ? title : nameOf(n), role: src?.role ?? "specialist", instructions: n.instructions,
      input_schema: src?.input ?? schema("task"), output_schema: src?.output ?? schema("result"),
      allowed_tools: n.tools, allowed_delegates: single ? src?.delegates ?? [] : [],
      limits: { ...limits, max_tool_calls: Math.max(limits.max_tool_calls, n.tools.length ? STEP.tools : 1), max_model_turns: n.turns, timeout_seconds: n.seconds },
      model_policy: n.model ? { default_model: n.model } : undefined,
    };
  };
  if (single) return [specialist(steps[0])];

  const plan = stages.map((g, i) => `${i + 1}. ${g.map((n) => idOf.get(n.id)).join(" and ")}${g.length > 1 ? " (in parallel)" : ""}`).join("\n");
  const specialists = steps.map(specialist);
  const total = (k: "max_tokens" | "max_cost_usd" | "max_tool_calls") => specialists.reduce((a, x) => a + x.limits[k], 0);
  const orchestrator: Spec = {
    id: base, version, name: title, role: "orchestrator",
    instructions: `${f.goal.trim() ? f.goal.trim() + "\n\n" : ""}Delegate to these specialists in order. Steps in the same group run at the same time, and the next group waits for all of them:\n${plan}\nReturn the last group's result.`,
    input_schema: f.source?.input ?? schema("task"), output_schema: f.source?.output ?? schema("result"),
    allowed_tools: [], allowed_delegates: steps.map((n) => idOf.get(n.id)!),
    // A run is held to the lead's limits, so they have to cover the whole team.
    limits: {
      max_delegations: steps.length,
      max_concurrent_agents: Math.max(...stages.map((g) => g.length)),
      max_tool_calls: total("max_tool_calls"),
      max_model_turns: 6 + steps.length * 2,
      max_tokens: total("max_tokens") + STEP.tokens,
      max_cost_usd: total("max_cost_usd"),
      timeout_seconds: stages.reduce((a, g) => a + Math.max(...g.map((n) => n.seconds)), 0) + 60,
    },
  };
  return [...specialists, orchestrator];
}
