"use client";

import { useRouter } from "next/navigation";
import { useEffect, useRef, useState } from "react";
import Icon from "@/components/ui/Icon";
import { inputFields, startable, type InputField } from "@/lib/agents";
import { DEMO_MODEL, useCatalog } from "@/lib/packs";
import { useStore } from "@/lib/store";
import type { Limits } from "@/lib/types";
import s from "./NewRunDialog.module.css";

const FIELDS: [keyof Limits, string][] = [["turns", "turns"], ["tools", "tools"], ["delegations", "delegations"], ["parallel", "parallel"], ["seconds", "seconds"]];

const label = (f: InputField) => f.name.replace(/_/g, " ") + (f.required ? "" : " (optional)");

/** Form text turned into the type the agent's schema asks for. Throws with a message a person can act on. */
function parse(f: InputField, raw: string): unknown {
  if (f.type === "string") return raw.trim();
  if (f.type === "number" || f.type === "integer") {
    const n = Number(raw);
    if (!Number.isFinite(n) || (f.type === "integer" && !Number.isInteger(n))) throw new Error(`${f.name} must be a number`);
    return n;
  }
  if (f.type === "boolean") return raw === "true";
  if (f.type === "array" && !raw.trim().startsWith("[")) return raw.split("\n").map((line) => line.trim()).filter(Boolean);
  try { return JSON.parse(raw); } catch { throw new Error(`${f.name} must be JSON`); }
}

/** Starts a run: the fields the agent asks for, an optional model, and limits that begin at the agent's own. */
export default function NewRunDialog({ open, onClose, agent: initial }: { open: boolean; onClose: () => void; agent?: string }) {
  const ref = useRef<HTMLDialogElement>(null);
  const { startRun, toast, agents, agentById } = useStore();
  const { models, defaultModel } = useCatalog();
  const router = useRouter();
  const entry = agents.filter(startable);
  const [agent, setAgent] = useState("");
  const [values, setValues] = useState<Record<string, string>>({});
  const [model, setModel] = useState("");
  const [limits, setLimits] = useState<Limits>({ turns: 8, tools: 4, delegations: 2, parallel: 2, seconds: 60 });
  const [busy, setBusy] = useState(false);
  const def = agentById(agent);
  const fields = def ? inputFields(def) : [];
  const value = (f: InputField) => values[f.name] ?? (f.required ? f.options[0] : undefined) ?? "";
  const missing = fields.some((f) => f.required && !value(f).trim());
  const used = model || def?.model || defaultModel;

  const pick = (id: string) => {
    setAgent(id);
    const next = agentById(id);
    if (next) setLimits(next.limits);
  };

  useEffect(() => {
    const d = ref.current;
    if (!d) return;
    if (open && !d.open) {
      const first = initial && entry.some((a) => a.id === initial) ? initial : entry[0]?.id;
      if (first) pick(first);
      d.showModal();
    }
    if (!open && d.open) d.close();
  }, [open]); // eslint-disable-line react-hooks/exhaustive-deps

  const go = async () => {
    if (missing || !def || busy) return;
    setBusy(true);
    try {
      const input: Record<string, unknown> = {};
      for (const f of fields) if (value(f).trim()) input[f.name] = parse(f, value(f));
      const id = await startRun({ agent, input, limits, model: model || undefined });
      setValues({});
      onClose();
      toast("Run started");
      router.push(`/live-run/${id}`);
    } catch (err) {
      toast(err instanceof Error ? err.message : "The run could not be started");
    } finally {
      setBusy(false);
    }
  };

  return (
    <dialog ref={ref} className={s.modal} onClose={onClose} onClick={(e) => e.target === ref.current && onClose()}>
      <div className={s.fm}>
        <h3>New run</h3>
        {entry.length === 0 ? <p className="muted">There is no agent you can start yet. Build one on the Agents page.</p> : (
          <>
            <label>agent
              <select className="input" value={agent} onChange={(e) => pick(e.target.value)}>
                {entry.map((a) => <option key={a.id} value={a.id}>{a.name}</option>)}
              </select>
            </label>
            {fields.map((f, i) => (
              <label key={f.name}>{label(f)}
                {f.options.length > 0 ? (
                  <select className="input" value={value(f)} onChange={(e) => setValues({ ...values, [f.name]: e.target.value })}>
                    {!f.required && <option value="" />}
                    {f.options.map((o) => <option key={o} value={o}>{o}</option>)}
                  </select>
                ) : i === 0 || f.type === "array" || f.type === "object" ? (
                  <textarea className="input" value={value(f)} placeholder={f.type === "array" ? "One per line" : f.type === "object" ? "JSON" : ""} onChange={(e) => setValues({ ...values, [f.name]: e.target.value })} />
                ) : (
                  <input className="input" value={value(f)} onChange={(e) => setValues({ ...values, [f.name]: e.target.value })} />
                )}
              </label>
            ))}
            <label>model
              <select className="input" value={model} onChange={(e) => setModel(e.target.value)}>
                <option value="">{def?.model ? `The agent's own (${def.model})` : defaultModel ? `Service default (${defaultModel})` : "Service default"}</option>
                {models.map((m) => <option key={m.id} value={m.id}>{m.name}</option>)}
              </select>
            </label>
            {used === DEMO_MODEL && <p className={s.note}>This run uses the scripted demo. Tools and approvals are real, but no AI makes the decisions.</p>}
            <div>
              <label style={{ marginBottom: 6 }}>limits</label>
              <div className={s.lims}>
                {FIELDS.map(([k, l]) => (
                  <label key={k}>{l}<input className="input mono" type="number" min={1} value={limits[k]} onChange={(e) => setLimits({ ...limits, [k]: +e.target.value || 1 })} /></label>
                ))}
              </div>
            </div>
          </>
        )}
      </div>
      <div className={s.ft}>
        <button type="button" className="btn ghost" onClick={onClose}>Cancel</button>
        <button type="button" className="btn solid" disabled={busy || !def || missing} onClick={() => { void go(); }}><Icon name="play" size={15} />{busy ? "Starting…" : "Start"}</button>
      </div>
    </dialog>
  );
}
