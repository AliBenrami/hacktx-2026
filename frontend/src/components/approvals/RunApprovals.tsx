"use client";

import { useState } from "react";
import { agentApi, type RunApproval } from "@/lib/api";
import { useStore } from "@/lib/store";
import type { RunPlan } from "@/lib/types";
import s from "./RunApprovals.module.css";

/**
 * Tool calls this run is holding. The exact input is shown because approving
 * sends it as is, through the accounts of whoever started the run.
 */
export default function RunApprovals({ plan }: { plan: RunPlan }) {
  const { agentById, refresh, toast } = useStore();
  const [answered, setAnswered] = useState<string[]>([]);
  const [busy, setBusy] = useState<string | null>(null);
  const held = plan.approvals.filter((a) => !answered.includes(a.id));
  if (held.length === 0) return null;

  async function decide(a: RunApproval, decision: "approve" | "reject") {
    setBusy(a.id);
    try {
      await agentApi.decide(plan.id, a.id, decision);
      setAnswered((ids) => [...ids, a.id]);
      toast(decision === "approve" ? "Approved" : "Rejected");
      await refresh();
    } catch (err) {
      toast(err instanceof Error ? err.message : "The decision was not recorded");
    } finally {
      setBusy(null);
    }
  }

  return (
    <section className={`card rise ${s.banner}`} aria-label="Approvals">
      {held.map((a) => (
        <div key={a.id} className={s.item}>
          <div className={s.what}>
            <b>{agentById(a.agent_id)?.name ?? a.agent_id} wants to use <span className="mono">{a.tool_id}</span></b>
            <dl>
              {fields(a.input).map(([name, value]) => <div key={name}><dt>{name}</dt><dd>{value}</dd></div>)}
            </dl>
          </div>
          {plan.canDecide ? (
            <div className={s.actions}>
              <button type="button" className="btn sm solid" disabled={busy === a.id} onClick={() => { void decide(a, "approve"); }}>Approve</button>
              <button type="button" className="btn sm" disabled={busy === a.id} onClick={() => { void decide(a, "reject"); }}>Reject</button>
            </div>
          ) : <p>Only the person who started this run or an administrator can answer.</p>}
        </div>
      ))}
    </section>
  );
}

function fields(input: unknown): [string, string][] {
  const show = (v: unknown) => (typeof v === "string" ? v : JSON.stringify(v, null, 2));
  if (input && typeof input === "object" && !Array.isArray(input)) return Object.entries(input).map(([k, v]) => [k.replace(/_/g, " "), show(v)]);
  return input === undefined || input === null ? [["input", "The service did not report the input. Reject this call if you are unsure."]] : [["input", show(input)]];
}
