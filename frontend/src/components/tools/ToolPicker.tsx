import Icon from "@/components/ui/Icon";
import { packIcon, toolLabel, usable, writes, type Pack } from "@/lib/packs";
import s from "./ToolPicker.module.css";

/** Checkboxes for every tool, grouped by the service it belongs to. */
export default function ToolPicker({ packs, selected, onToggle }: { packs: Pack[]; selected: string[]; onToggle: (id: string) => void }) {
  if (packs.length === 0) return null;
  return (
    <div className={s.packs}>
      {packs.map((p) => {
        const on = p.tools.filter((t) => selected.includes(t.id)).length;
        return (
          <details key={p.id} className={s.pack} open={on > 0 || undefined}>
            <summary>
              <Icon name={packIcon(p.id)} size={15} />
              <span>{p.name}</span>
              <small>{on > 0 ? `${on} on` : usable(p) ? p.tools.length : "not connected"}</small>
            </summary>
            {p.tools.map((t) => (
              <label key={t.id} className={s.toolRow} title={t.description}>
                <input type="checkbox" checked={selected.includes(t.id)} onChange={() => onToggle(t.id)} />
                <span>{toolLabel(t)}</span>
                {writes(t) && <span className="tag warn">asks first</span>}
              </label>
            ))}
          </details>
        );
      })}
    </div>
  );
}
