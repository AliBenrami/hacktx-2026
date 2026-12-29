"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { FormEvent, useEffect, useState } from "react";
import { useEmployee } from "@/components/shell/ConsoleGate";
import PageHeader from "@/components/shell/PageHeader";
import { canRequest } from "@/lib/permissions";
import { loadMembers, stateLabel, stateTone, type Member, type RequestRow } from "@/lib/requests";
import { nmc } from "@/product/nmc3/client";
import s from "./requests.module.css";

export default function RequestsPage() {
  const router = useRouter();
  const asks = canRequest(useEmployee()?.roles);
  const [items, setItems] = useState<RequestRow[] | null>(null);
  const [members, setMembers] = useState<Member[]>([]);
  const [title, setTitle] = useState("");
  const [outcome, setOutcome] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    nmc<{ items: RequestRow[] }>("/api/v1/requests").then((data) => setItems(data.items)).catch((err: Error) => { setItems([]); setError(err.message); });
    loadMembers().then(setMembers).catch(() => { /* names are a nicety; the list works without them */ });
  }, []);

  async function create(event: FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      const created = await nmc<RequestRow>("/api/v1/requests", { method: "POST", body: JSON.stringify({ title: title.trim(), outcome: outcome.trim() }) });
      router.push(`/requests/${created.id}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "The request could not be saved");
      setBusy(false);
    }
  }

  return (
    <>
      <PageHeader title="Requests" sub="Ask for an agent. Someone else builds it, and a second person approves it before anyone uses it." />
      {error && <p className={s.error} role="alert">{error}</p>}
      <div className={asks ? s.layout : undefined}>
        <section className="card">
          <div className="ch"><h2>All requests</h2><span className="n">{items?.length || ""}</span></div>
          {items?.length === 0 && <p className={s.empty}>No requests yet.{asks && " Describe the first one."}</p>}
          <div className="rows">
            {items?.map((r) => (
              <Link key={r.id} href={`/requests/${r.id}`} className={s.row}>
                <div><b>{r.title}</b><small>{members.find((m) => m.user_id === r.requester_id)?.display_name ?? "Someone"} · {r.outcome}</small></div>
                <span className={`tag ${stateTone(r.state)}`}>{stateLabel(r.state)}</span>
              </Link>
            ))}
          </div>
        </section>
        {asks && <section className="card">
          <div className="ch"><h2>New request</h2></div>
          <form className={s.form} onSubmit={(e) => void create(e)}>
            <label>What do you need?
              <input className="input" value={title} placeholder="e.g. Sort incoming bug reports" onChange={(e) => setTitle(e.target.value)} required />
            </label>
            <label>What should be true when it works?
              <textarea className="input" rows={4} value={outcome} placeholder="e.g. Every new bug has a severity and an owner within an hour" onChange={(e) => setOutcome(e.target.value)} required />
            </label>
            <button className="btn solid" type="submit" disabled={busy}>Save draft</button>
          </form>
        </section>}
      </div>
    </>
  );
}
