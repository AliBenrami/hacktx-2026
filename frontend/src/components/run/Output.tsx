import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import Icon from "@/components/ui/Icon";
import { words } from "@/lib/format";
import type { RunView } from "@/lib/types";
import s from "./Output.module.css";

export function OutputBadge({ view }: { view: RunView }) {
  if (view.state !== "SUCCEEDED") return null;
  return <span className={s.ok}><Icon name="badge-check" size={14} />schema valid</span>;
}

/** The run's structured output exactly as the service returned it. */
export default function Output({ view }: { view: RunView }) {
  if (view.state === "CANCELLED") return <div className={s.empty}><Icon name="circle-slash" />Cancelled</div>;
  if (view.state === "FAILED") return <div className={`${s.empty} ${s.fail}`}><Icon name="shield-x" /><span>{view.plan.errorDetail || (view.plan.error ? words(view.plan.error) : "Run failed")}</span></div>;
  if (view.state !== "SUCCEEDED") {
    return (
      <div className={s.skel}>
        {[0, 1, 2].map((i) => (
          <div key={i}><i className={s.sq} /><span><i style={{ width: "46%" }} /><i style={{ width: "72%", opacity: 0.6 }} /></span><i className={s.c} /></div>
        ))}
      </div>
    );
  }
  const out = view.plan.output;
  const strings = out && typeof out === "object"
    ? Object.values(out as Record<string, unknown>).filter((v): v is string => typeof v === "string" && v.length > 0)
    : [];
  const headline = typeof out === "string" ? out : strings[0];
  const raw = <pre className="mono" style={{ margin: 0, fontSize: 12, color: "var(--ink-2)", whiteSpace: "pre-wrap", overflowWrap: "anywhere" }}>{JSON.stringify(out ?? null, null, 2)}</pre>;
  // One text answer says everything; anything else also needs its structure shown.
  const whole = headline !== undefined && (typeof out === "string" || Object.keys(out as object).length === 1);
  return (
    <div className={s.out}>
      {headline && <div className={s.text}><Markdown remarkPlugins={[remarkGfm]}>{headline}</Markdown></div>}
      {whole ? <details><summary>JSON</summary>{raw}</details> : raw}
    </div>
  );
}
