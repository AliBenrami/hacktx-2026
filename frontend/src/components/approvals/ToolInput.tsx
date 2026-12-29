import s from "./ToolInput.module.css";

/** The exact input of a tool call someone is asked to approve. */
export default function ToolInput({ input }: { input: unknown }) {
  return (
    <dl className={s.input}>
      {fields(input).map(([name, value]) => <div key={name}><dt>{name}</dt><dd>{value}</dd></div>)}
    </dl>
  );
}

/** The exact change to each file someone is asked to approve. */
export function FileChanges({ files }: { files: { file: string; patch: string }[] }) {
  return (
    <dl className={`${s.input} ${s.files}`}>
      {files.map(({ file, patch }) => <div key={file}><dt>{file}</dt><dd>{patch || "The service did not report the change. Reject this if you are unsure."}</dd></div>)}
    </dl>
  );
}

function fields(input: unknown): [string, string][] {
  const show = (v: unknown) => (typeof v === "string" ? v : JSON.stringify(v, null, 2));
  if (input && typeof input === "object" && !Array.isArray(input) && Object.keys(input).length) return Object.entries(input).map(([k, v]) => [k.replace(/_/g, " "), show(v)]);
  return input === undefined || input === null ? [["input", "The service did not report the input. Reject this call if you are unsure."]] : [["input", show(input)]];
}
