import { useEffect, useRef, useState } from "react";
import { useShallow } from "zustand/react/shallow";
import { Code } from "./Code";
import * as doc from "./doc";
import { FetchSchema } from "./FetchSchema";
import { allProblems, useStore } from "./store";
import type { Diagnostic } from "./types.gen";

export function BottomPanel() {
  const [tab, setTab] = useState<"code" | "problems">("code");
  const [open, setOpen] = useState(true);
  const [height, setHeight] = useState(260);
  const problems = useStore(useShallow(allProblems));
  const missing = useStore((s) => s.generated?.missing) ?? [];
  const errors = problems.filter((d) => d.severity === "error").length;
  const drag = useRef<{ y: number; height: number } | null>(null);

  const pick = (t: typeof tab) => {
    setOpen(!open || t !== tab);
    setTab(t);
  };
  return (
    <section className="output" style={{ height: open ? height : undefined }} aria-label="Output">
      <div
        className="grip"
        onPointerDown={(e) => {
          drag.current = { y: e.clientY, height };
          e.currentTarget.setPointerCapture(e.pointerId);
        }}
        onPointerMove={(e) => drag.current && setHeight(Math.min(window.innerHeight - 200, Math.max(120, drag.current.height + drag.current.y - e.clientY)))}
        onPointerUp={() => (drag.current = null)}
      />
      <div className="tabs" role="tablist" aria-label="Output">
        <button role="tab" aria-selected={open && tab === "code"} onClick={() => pick("code")}>Generated HCL</button>
        <button role="tab" aria-selected={open && tab === "problems"} onClick={() => pick("problems")}>
          Problems
          {problems.length + missing.length > 0 && <span className={errors ? "count bad" : "count"}>{problems.length + missing.length}</span>}
        </button>
      </div>
      {open && (tab === "code" ? <Preview /> : <Problems problems={problems} />)}
    </section>
  );
}

function Preview() {
  const generated = useStore((s) => s.generated);
  const selection = useStore((s) => s.selection);
  const [picked, setPicked] = useState("main.tf");
  const files = generated?.files ?? [];
  const spans = selection.flatMap((id) => generated?.nodes[id] ?? []);

  // Follow the selection to its file, but let the author look elsewhere after.
  const target = spans[0]?.file;
  const chosen = selection.join();
  useEffect(() => {
    if (target) setPicked(target);
  }, [target, chosen]);

  if (generated?.problems.length) return <p className="hint pad">There is no output until the errors under Problems are fixed.</p>;
  const file = files.find((f) => f.name === picked) ?? files[0];
  if (!file) return <p className="hint pad">The files will appear here as you add things.</p>;
  return (
    <div className="preview">
      <div className="tabs side" role="tablist" aria-label="Files">
        {files.map((f) => <button key={f.name} role="tab" aria-selected={f === file} onClick={() => setPicked(f.name)}>{f.name}</button>)}
      </div>
      <Code label={file.name} value={file.content} highlight={spans.filter((s) => s.file === file.name)} />
    </div>
  );
}

function Problems({ problems }: { problems: Diagnostic[] }) {
  const project = useStore((s) => s.project);
  const missing = useStore((s) => s.generated?.missing) ?? [];
  const { show, select } = useStore.getState();
  const go = (d: Diagnostic) => {
    if (d.nodeId) show(d.nodeId);
    const edge = project.edges?.find((e) => e.id === d.edgeId);
    if (edge) select([], { source: edge.source, target: edge.target });
  };
  return (
    <div className="problems">
      {missing.map((m) => {
        const name = m.ref ?? `${m.module} ${m.version ?? ""}`.trim();
        if (!m.fetchable) return <p key={name} className="notice error"><span className="mono">{name}</span>: {m.error}</p>;
        return m.module ? (
          <FetchSchema key={name} module={{ source: m.module, version: m.version ?? "" }} reason={`${name} is not checked, because its inputs and outputs are not known yet.`} />
        ) : (
          <FetchSchema key={name} provider={name} reason={`${name} is not checked against its schema, because that is not on this computer.`} />
        );
      })}
      {problems.length === 0 && missing.length === 0 && <p className="hint">No problems found.</p>}
      <ul>
        {problems.map((d, i) => {
          const node = d.nodeId ? doc.nodeById(project, d.nodeId) : undefined;
          return (
            <li key={i}>
              <button onClick={() => go(d)} disabled={!node && !d.edgeId}>
                <span className={`severity ${d.severity}`}>{d.severity}</span>
                {node && <span className="mono">{doc.address(node)}{d.field ? `.${d.field}` : ""}</span>}
                {!node && d.file && <span className="mono">{d.file}{d.line ? `:${d.line}` : ""}</span>}
                <span>{d.message}{d.detail && <small>{d.detail}</small>}</span>
              </button>
            </li>
          );
        })}
      </ul>
    </div>
  );
}
