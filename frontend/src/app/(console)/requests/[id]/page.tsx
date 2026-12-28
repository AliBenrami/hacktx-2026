"use client";

import Link from "next/link";
import { useParams } from "next/navigation";
import { useCallback, useEffect, useState } from "react";
import PageHeader from "@/components/shell/PageHeader";
import { useEmployee } from "@/components/shell/ConsoleGate";
import ToolPicker from "@/components/tools/ToolPicker";
import Icon from "@/components/ui/Icon";
import { useCatalog, writes } from "@/lib/packs";
import {
  loadMembers, loadRequest, specDocument, specForm, stateLabel, stateTone,
  type Detail, type Member, type RequestRow, type SpecForm,
} from "@/lib/requests";
import { nmc } from "@/product/nmc3/client";
import s from "../requests.module.css";

const STAGES: [string, string[]][] = [
  ["Asked", ["draft"]],
  ["Checked by intake", ["submitted", "triage", "needs_information"]],
  ["Specified and approved", ["accepted"]],
  ["Built", ["in_delivery"]],
  ["Accepted", ["ready_for_acceptance"]],
  ["Done", ["fulfilled"]],
];

export default function RequestPage() {
  const { id } = useParams<{ id: string }>();
  const me = useEmployee();
  const [detail, setDetail] = useState<Detail | null>(null);
  const [members, setMembers] = useState<Member[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const reload = useCallback(() => loadRequest(id).then(setDetail).catch((err: Error) => setError(err.message)), [id]);
  useEffect(() => {
    void reload();
    loadMembers().then(setMembers).catch((err: Error) => setError(err.message));
  }, [reload]);

  /** Runs one step, then shows the state the server ended up in. */
  const act = async (work: () => Promise<unknown>) => {
    setBusy(true);
    setError("");
    try { await work(); } catch (err) { setError(err instanceof Error ? err.message : "That did not work"); }
    await reload();
    setBusy(false);
  };

  if (!detail) return <p className="muted">{error || "Loading…"}</p>;
  const { request } = detail;
  const name = (user: string) => members.find((m) => m.user_id === user)?.display_name ?? "someone";
  const at = STAGES.findIndex(([, states]) => states.includes(request.state));

  return (
    <>
      <PageHeader
        crumbs={<><Link href="/requests">Requests</Link><span>/</span><b>{request.title}</b></>}
        title={<><span>{request.title}</span><span className={`tag ${stateTone(request.state)}`}>{stateLabel(request.state)}</span></>}
        sub={`Asked for by ${name(request.requester_id)}`}
      />
      {error && <p className={s.error} role="alert">{error}</p>}
      <div className={s.layout}>
        <div className={s.main}>
          <NextStep detail={detail} me={me?.user_id ?? ""} roles={me?.roles ?? []} members={members} name={name} busy={busy} act={act} />
          <Specification detail={detail} roles={me?.roles ?? []} busy={busy} act={act} />
          {detail.clarifications.length > 0 && (
            <section className="card">
              <div className="ch"><h2>Questions</h2></div>
              <div className="rows">
                {detail.clarifications.map((c) => <div key={c.id} className={s.qa}><b>{c.question}</b><p>{c.answer ?? "Not answered yet."}</p></div>)}
              </div>
            </section>
          )}
        </div>
        <aside className={s.main}>
          <section className="card">
            <div className="ch"><h2>Progress</h2></div>
            <ol className={s.steps}>
              {STAGES.map(([label], i) => (
                <li key={label} aria-current={i === at ? "step" : undefined}>
                  {i < at || request.state === "fulfilled" ? <Icon name="check" size={14} className={s.done} /> : <i className={`dot ${i === at ? "c-run" : ""}`} />}
                  {label}
                </li>
              ))}
            </ol>
          </section>
          <Budget detail={detail} roles={me?.roles ?? []} busy={busy} act={act} />
          <Release detail={detail} roles={me?.roles ?? []} busy={busy} act={act} />
        </aside>
      </div>
    </>
  );
}

type Act = (work: () => Promise<unknown>) => Promise<void>;
type Part = { detail: Detail; roles: string[]; busy: boolean; act: Act };

const post = <T,>(path: string, body: Record<string, unknown> = {}) => nmc<T>(`/api/v1${path}`, { method: "POST", body: JSON.stringify(body) });
const has = (roles: string[], ...any: string[]) => any.some((r) => roles.includes(r));

/** What has to happen next, with buttons only for the person who can do it. */
function NextStep({ detail, me, roles, members, name, busy, act }: Part & { me: string; members: Member[]; name: (id: string) => string }) {
  const { request, specification: spec, approvals } = detail;
  const [title, setTitle] = useState(request.title);
  const [outcome, setOutcome] = useState(request.outcome);
  const [text, setText] = useState("");
  const reviewers = members.filter((m) => m.roles.includes("release_approver") && m.user_id !== me);
  const [reviewer, setReviewer] = useState("");
  const chosen = reviewer || reviewers[0]?.user_id || "";

  const mine = request.requester_id === me;
  const intake = has(roles, "ai_intake", "administrator");
  const engineer = has(roles, "ai_engineer", "administrator");
  const deliverer = engineer || has(roles, "operator");
  const v = { expected_version: request.version };
  const step = (verb: string, body = {}) => () => act(() => post(`/requests/${request.id}/${verb}`, { ...v, ...body }));
  const handover = detail.handovers.filter((h) => h.state !== "cancelled" && h.state !== "returned").at(-1);
  const pending = approvals.find((a) => a.state === "pending");
  const open = detail.clarifications.find((c) => !c.answer);

  const button = (label: string, run: () => unknown, solid = true, off = false) => (
    <button type="button" className={`btn ${solid ? "solid" : ""}`} disabled={busy || off} onClick={() => { void run(); }}>{label}</button>
  );
  const wait = (who: string) => <p className="muted">Waiting for {who}.</p>;
  const note = (label: string, placeholder: string) => (
    <label>{label}<textarea className="input" rows={3} value={text} placeholder={placeholder} onChange={(e) => setText(e.target.value)} /></label>
  );
  const decide = (decision: string) => () => act(async () => {
    await post(`/approvals/${pending!.id}/decide`, { decision, expected_version: pending!.version, comment: text.trim() });
    setText("");
  });

  let body: React.ReactNode;
  if (request.state === "draft") {
    body = mine ? <>
      <label>What do you need?<input className="input" value={title} onChange={(e) => setTitle(e.target.value)} /></label>
      <label>What should be true when it works?<textarea className="input" rows={4} value={outcome} onChange={(e) => setOutcome(e.target.value)} /></label>
      <div className={s.actions}>{button("Send request", () => act(async () => {
        const saved = await post<RequestRow>(`/requests/${request.id}/save`, { ...v, title: title.trim(), outcome: outcome.trim() });
        await post(`/requests/${request.id}/submit`, { expected_version: saved.version });
      }), true, !title.trim() || !outcome.trim())}</div>
    </> : wait(`${name(request.requester_id)} to send it`);
  } else if (request.state === "submitted") {
    body = intake ? <div className={s.actions}>{button("Start checking", step("triage"))}</div> : wait("someone on intake to pick it up");
  } else if (request.state === "triage") {
    body = intake ? <>
      {note("Anything unclear?", "Ask the requester a question, or accept the request as it is.")}
      <div className={s.actions}>
        {button("Accept", step("accept"))}
        {button("Ask", async () => { await step("clarify", { question: text.trim() })(); setText(""); }, false, !text.trim())}
        {button("Turn down", step("reject"), false)}
      </div>
    </> : wait("intake to decide");
  } else if (request.state === "needs_information") {
    body = mine && open ? <>
      <p>{open.question}</p>
      {note("Your answer", "")}
      <div className={s.actions}>{button("Answer", async () => { await step("answer", { clarification_id: open.id, answer: text.trim() })(); setText(""); }, true, !text.trim())}</div>
    </> : wait(`${name(request.requester_id)} to answer`);
  } else if (request.state === "accepted" && (!spec.id || spec.state === "draft" || spec.state === "changes_requested")) {
    body = engineer ? <p>{spec.id ? "Finish the specification below and send it for review." : "Write the specification below: what the agent does, which tools it may use, and how to tell that it works."}</p> : wait("an engineer to write the specification");
  } else if (request.state === "accepted" && spec.state === "in_review") {
    body = pending ? (pending.reviewer_id === me ? <>
      <p>You are asked to approve this specification.</p>
      {note("Comment", "Say what convinced you, or what has to change")}
      <div className={s.actions}>
        {button("Approve", decide("approved"))}
        {button("Ask for changes", decide("changes_requested"), false, !text.trim())}
        {button("Reject", decide("rejected"), false, !text.trim())}
      </div>
    </> : wait(`${name(pending.reviewer_id)} to review the specification`)) : has(roles, "ai_engineer") ? (reviewers.length ? <>
      <label>Who should review it?
        <select className="input" value={chosen} onChange={(e) => setReviewer(e.target.value)}>{reviewers.map((m) => <option key={m.user_id} value={m.user_id}>{m.display_name}</option>)}</select>
      </label>
      <div className={s.actions}>{button("Ask for approval", () => act(() => post(`/requests/${request.id}/approvals`, { reviewer_id: chosen })))}</div>
    </> : <p>Nobody else has the release approver role, so this cannot be approved yet.</p>) : wait("an engineer to pick a reviewer");
  } else if (request.state === "accepted" && spec.state === "approved") {
    body = engineer ? <div className={s.actions}>{button("Start building", step("start-delivery"))}</div> : wait("an engineer to start building");
  } else if (request.state === "in_delivery") {
    body = !deliverer ? (handover?.state === "sent" && mine ? <div className={s.actions}>{button("I have it", () => act(() => post(`/handovers/${handover.id}/acknowledge`, { expected_version: handover.version })))}</div> : wait("the agent to be built")) : <>
      <p>Build and publish the agent, then hand it over.</p>
      <div className={s.actions}>
        <Link href={`/agents/new?request=${request.id}`} className="btn solid"><Icon name="bot" size={15} />Build this agent</Link>
        {(!handover || handover.state === "draft") && button("Hand it over", () => act(async () => {
          const h = handover ?? await post<{ id: string; version: number }>(`/requests/${request.id}/handovers`);
          await post(`/handovers/${h.id}/send`, { expected_version: h.version });
          await post(`/requests/${request.id}/ready`, v);
        }), false)}
        {handover && handover.state !== "draft" && button("Ready for acceptance", step("ready"), false)}
      </div>
    </>;
  } else if (request.state === "ready_for_acceptance") {
    body = mine && handover ? <>
      <p>The agent is ready. Try it on the Agents page, then accept it.</p>
      <div className={s.actions}>{button("Accept the agent", () => act(async () => {
        if (handover.state === "sent") await post(`/handovers/${handover.id}/acknowledge`, { expected_version: handover.version });
        await post(`/requests/${request.id}/fulfill`, v);
      }))}</div>
    </> : wait(`${name(request.requester_id)} to accept it`);
  } else if (request.state === "cancelled" || request.state === "rejected") {
    body = mine ? <div className={s.actions}>{button("Reopen as a draft", step("reopen", { reason: "Reopened by the requester" }))}</div> : <p className="muted">This request is closed.</p>;
  } else {
    body = <p className="muted">{request.state === "fulfilled" ? "This request is done." : "Nothing to do right now."}</p>;
  }

  const canCancel = mine && !["draft", "fulfilled", "cancelled", "rejected"].includes(request.state);
  return (
    <section className="card">
      <div className="ch"><h2>Next step</h2>{canCancel && <div className="right"><button type="button" className="btn ghost sm" disabled={busy} onClick={() => { void step("cancel", { reason: "Cancelled by the requester" })(); }}>Cancel request</button></div>}</div>
      <div className={s.form}>{request.state !== "draft" && <p>{request.outcome}</p>}{body}</div>
    </section>
  );
}

/** What the agent has to do. Editable by an engineer until it is approved. */
function Specification({ detail, roles, busy, act }: Part) {
  const { request, specification: spec } = detail;
  const catalog = useCatalog();
  const [form, setForm] = useState<SpecForm>(() => specForm(request, spec.document));
  const set = (change: Partial<SpecForm>) => setForm((f) => ({ ...f, ...change }));
  if (!spec.id && !["accepted", "in_delivery"].includes(request.state)) return null;

  const editable = has(roles, "ai_engineer", "administrator") && request.state === "accepted" && (!spec.id || spec.state === "draft" || spec.state === "changes_requested");
  const saved = specForm(request, spec.document);
  const ready = form.purpose.trim() && form.instructions.trim() && form.criteria.trim();
  const save = async () => {
    const document = specDocument(request, form, catalog.packs.some((p) => p.tools.some((t) => writes(t) && form.tools.includes(t.id))));
    return spec.id
      ? nmc<{ id: string; version: number }>(`/api/v1/specifications/${spec.id}/revisions`, { method: "POST", body: JSON.stringify({ expected_version: spec.version, document }) })
      : nmc<{ id: string; version: number }>(`/api/v1/requests/${request.id}/specifications`, { method: "POST", body: JSON.stringify({ document }) });
  };

  return (
    <section className="card">
      <div className="ch"><h2>Specification</h2>{spec.state && <span className={`tag ${stateTone(spec.state)}`}>{stateLabel(spec.state)}</span>}</div>
      {editable ? (
        <div className={s.form}>
          <label>Purpose<textarea className="input" rows={2} value={form.purpose} onChange={(e) => set({ purpose: e.target.value })} /></label>
          <label>Instructions for the agent<textarea className="input" rows={5} value={form.instructions} onChange={(e) => set({ instructions: e.target.value })} /></label>
          <div className={s.pair}>
            <label>Model
              <select className="input" value={form.model} onChange={(e) => set({ model: e.target.value })}>
                <option value="">Service default</option>
                {form.model && !catalog.models.some((m) => m.id === form.model) && <option value={form.model}>{form.model}</option>}
                {catalog.models.map((m) => <option key={m.id} value={m.id}>{m.name}</option>)}
              </select>
            </label>
            <label>Budget per run ($)<input className="input" type="number" min={0} step="0.1" value={form.usd} onChange={(e) => set({ usd: e.target.value })} /></label>
          </div>
          <label>How do we know it works?<textarea className="input" rows={3} value={form.criteria} placeholder="What to check before anyone uses it" onChange={(e) => set({ criteria: e.target.value })} /></label>
          <ToolPicker packs={catalog.packs} selected={form.tools} onToggle={(id) => set({ tools: form.tools.includes(id) ? form.tools.filter((t) => t !== id) : [...form.tools, id] })} />
          <div className={s.actions}>
            <button type="button" className="btn solid" disabled={busy || !ready} onClick={() => { void act(async () => { const next = await save(); await post(`/specifications/${next.id}/submit-review`, { expected_version: next.version }); }); }}>Send for review</button>
            <button type="button" className="btn" disabled={busy} onClick={() => { void act(save); }}>Save</button>
          </div>
        </div>
      ) : spec.id ? (
        <div className={s.body}>
          <dl>
            <div><dt>Purpose</dt><dd>{saved.purpose}</dd></div>
            <div><dt>Instructions</dt><dd>{saved.instructions || "—"}</dd></div>
            <div><dt>Tools</dt><dd>{saved.tools.join(", ") || "None"}</dd></div>
            <div><dt>Model</dt><dd>{saved.model || "Service default"}</dd></div>
            <div><dt>Budget per run</dt><dd>${saved.usd}</dd></div>
            <div><dt>Works when</dt><dd>{saved.criteria || "—"}</dd></div>
          </dl>
        </div>
      ) : <p className={s.empty}>Not written yet.</p>}
    </section>
  );
}

function Budget({ detail, roles, busy, act }: Part) {
  const [amount, setAmount] = useState("");
  const { request, resources } = detail;
  const canAsk = has(roles, "requester", "ai_engineer", "budget_owner", "administrator") && !["fulfilled", "cancelled", "rejected"].includes(request.state);
  if (!canAsk && resources.length === 0) return null;
  return (
    <section className="card">
      <div className="ch"><h2>Budget and hardware</h2></div>
      <div className={s.form}>
        {resources.map((r) => (
          <div key={r.id} className={s.actions}>
            <span>{stateLabel(r.kind)}: {r.requested_amount ?? "—"} {r.unit}</span>
            {r.approved_amount !== null ? <span className="tag ok">{r.approved_amount} approved</span>
              : has(roles, r.kind === "budget" ? "budget_owner" : "hardware_owner", "administrator")
                ? <button type="button" className="btn sm" disabled={busy} onClick={() => { void act(() => post(`/resources/${r.id}/approve`, { amount: r.requested_amount })); }}>Approve</button>
                : <span className="tag">waiting</span>}
          </div>
        ))}
        {canAsk && <div className={s.pair}>
          <input className="input" type="number" min={1} value={amount} placeholder="Amount in USD" aria-label="Amount in USD" onChange={(e) => setAmount(e.target.value)} />
          <button type="button" className="btn" disabled={busy || !(Number(amount) > 0)} onClick={() => { void act(async () => { await post(`/requests/${request.id}/resources`, { kind: "budget", unit: "USD", amount: Number(amount) }); setAmount(""); }); }}>Ask</button>
        </div>}
      </div>
    </section>
  );
}

/** Opening the finished capability to everyone needs a recorded check that passed. */
function Release({ detail, roles, busy, act }: Part) {
  const [evidence, setEvidence] = useState("");
  const { specification: spec, catalog } = detail;
  if (spec.state !== "approved") return null;
  const can = has(roles, "ai_engineer", "release_approver", "administrator");
  const approver = has(roles, "release_approver", "administrator");
  const v = { expected_version: catalog?.version };
  const record = (passed: boolean) => () => act(async () => { await post(`/catalog/${catalog!.id}/evaluations`, { passed, evidence: evidence.trim() }); setEvidence(""); });
  const go = (label: string, work: () => unknown, solid = true, off = false) => <button type="button" className={`btn ${solid ? "solid" : ""}`} disabled={busy || off} onClick={() => { void work(); }}>{label}</button>;
  return (
    <section className="card">
      <div className="ch"><h2>Release</h2>{catalog && <span className={`tag ${stateTone(catalog.state)}`}>{stateLabel(catalog.state)}</span>}</div>
      <div className={s.form}>
        {!catalog && (can ? go("Open a release", () => act(() => post(`/specifications/${spec.id}/catalog`))) : <p className="muted">Not opened yet.</p>)}
        {catalog?.state === "draft" && (can ? go("Start testing", () => act(() => post(`/catalog/${catalog.id}/test`, v))) : <p className="muted">Waiting for testing.</p>)}
        {catalog && ["testing", "eligible"].includes(catalog.state) && can && <>
          <label>What did you check?<textarea className="input" rows={3} value={evidence} placeholder="What you ran and what came back" onChange={(e) => setEvidence(e.target.value)} /></label>
          <div className={s.actions}>{go("Passed", record(true), catalog.state === "testing", !evidence.trim())}{go("Failed", record(false), false, !evidence.trim())}</div>
        </>}
        {catalog?.state === "eligible" && (approver ? go("Publish", () => act(() => post(`/catalog/${catalog.id}/publish`, v))) : <p className="muted">A release approver can publish it now.</p>)}
        {catalog?.state === "published" && <p className="muted">This release is published.</p>}
      </div>
    </section>
  );
}
