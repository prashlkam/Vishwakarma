import { useReactFlow } from "@xyflow/react";
import { useEffect, useState } from "react";
import { api, ApiError } from "./api";
import * as doc from "./doc";
import { FetchSchema } from "./FetchSchema";
import { errorText, useStore } from "./store";
import type { SchemaMetadata, TypesResponse } from "./types.gen";

export const DRAG_TYPE = "application/x-vishwakarma-node";

/** Adds a node near the middle of what is visible, clear of the others. */
function useAdd() {
  const { screenToFlowPosition } = useReactFlow();
  return (spec: doc.NewNode) => {
    const box = document.querySelector(".canvas")!.getBoundingClientRect();
    const at = screenToFlowPosition({ x: box.x + box.width / 2 - 110, y: box.y + box.height / 3 });
    const { project, change, show } = useStore.getState();
    while (project.nodes?.some((n) => Math.abs(n.position.x - at.x) < 200 && Math.abs(n.position.y - at.y) < 80)) at.y += 90;
    const [next, id] = doc.addNode(project, spec, at);
    change(next);
    show(id);
  };
}

export function Palette() {
  const project = useStore((s) => s.project);
  const names = doc.providerNames(project);
  const [picked, setPicked] = useState("");
  const [adding, setAdding] = useState(false);
  const current = names.includes(picked) ? picked : (names[0] ?? "");
  return (
    <div className="palette">
      {names.length > 0 && !adding ? (
        <>
          <div className="tabs small" role="tablist" aria-label="Providers">
            {names.map((n) => <button key={n} role="tab" aria-selected={n === current} onClick={() => setPicked(n)}>{n}</button>)}
            <button onClick={() => setAdding(true)} aria-label="Add a provider">+</button>
          </div>
          <Types key={current} name={current} />
        </>
      ) : (
        <AddProvider
          onCancel={names.length > 0 ? () => setAdding(false) : undefined}
          onAdd={(name) => {
            setPicked(name);
            setAdding(false);
          }}
        />
      )}
      <AddModule />
    </div>
  );
}

const COMMON = ["hashicorp/aws", "hashicorp/azurerm", "hashicorp/google", "hashicorp/kubernetes", "hashicorp/random"];

function AddProvider({ onAdd, onCancel }: { onAdd: (name: string) => void; onCancel?: () => void }) {
  const [cached, setCached] = useState<SchemaMetadata[]>([]);
  const [other, setOther] = useState("");
  useEffect(() => void api.schemas().then((r) => setCached(r.schemas), () => {}), []);
  const taken = new Set(useStore((s) => s.project.providers)?.map((p) => p.source ?? `hashicorp/${p.name}`));
  const add = (source: string) => {
    const name = source.split("/").pop()!;
    // The newest version already here, so that it works without a download.
    const versions = cached.filter((c) => c.source === source).map((c) => c.version);
    const newest = versions.sort((a, b) => a.localeCompare(b, undefined, { numeric: true })).pop();
    useStore.getState().change((p) =>
      doc.addProvider(p, doc.compact({ name, source, version: newest && doc.constraintFor(newest) })),
    );
    onAdd(name);
  };
  const sources = [...new Set([...cached.map((c) => c.source), ...COMMON])].filter((s) => !taken.has(s));
  return (
    <div className="add-provider">
      <h3>{onCancel ? "Add a provider" : "Start with a provider"}</h3>
      <ul className="types">
        {sources.map((s) => (
          <li key={s}>
            <button onClick={() => add(s)}>
              <span className="mono">{s}</span>
              {cached.some((c) => c.source === s) && <span className="tag">ready</span>}
            </button>
          </li>
        ))}
      </ul>
      <form
        className="row"
        onSubmit={(e) => {
          e.preventDefault();
          if (/^[\w-]+\/[\w-]+$/.test(other.trim())) add(other.trim());
        }}
      >
        <input aria-label="Other provider" placeholder="namespace/name" value={other} onChange={(e) => setOther(e.target.value)} spellCheck={false} />
        <button>Add</button>
      </form>
      {onCancel && <button className="link" onClick={onCancel}>Cancel</button>}
    </div>
  );
}

function Types({ name }: { name: string }) {
  const add = useAdd();
  const epoch = useStore((s) => s.schemaEpoch);
  const ref = doc.providerRef(useStore((s) => s.project), name);
  const [query, setQuery] = useState("");
  const [result, setResult] = useState<TypesResponse | null>(null);
  const [problem, setProblem] = useState<{ text: string; missing: boolean } | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    const timer = setTimeout(() => {
      api.types({ name: "", source: ref.source, version: ref.version }, query, controller.signal).then(
        (r) => {
          setResult(r);
          setProblem(null);
        },
        (e: unknown) => {
          if (controller.signal.aborted) return;
          setResult(null);
          setProblem({ text: errorText(e), missing: e instanceof ApiError && e.status === 404 });
        },
      );
    }, 120);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [ref.source, ref.version, query, epoch]);

  if (problem?.missing)
    return (
      <FetchSchema
        provider={ref.version ? `${ref.source}@${ref.version}` : ref.source}
        onDone={(fetched) => {
          // Pin what was fetched, so the next person gets the same provider.
          if (ref.version) return;
          const version = doc.constraintFor(fetched);
          useStore.getState().change((p) => ({
            ...p,
            providers: p.providers?.map((c) => (c.name === name && !c.alias ? { ...c, source: ref.source, version } : c)),
          }));
        }}
      />
    );
  return (
    <>
      <input type="search" aria-label={`Search ${name} types`} placeholder={`Search ${name}`} value={query} spellCheck={false} onChange={(e) => setQuery(e.target.value)} />
      {problem && <p className="error-text">{problem.text}</p>}
      <ul className="types">
        {result?.types.map((t) => (
          <li key={`${t.kind}.${t.type}`}>
            <button
              draggable
              title="Click to add, or drag onto the canvas"
              onDragStart={(e) => {
                e.dataTransfer.setData(DRAG_TYPE, JSON.stringify({ ...t, provider: name }));
                e.dataTransfer.effectAllowed = "copy";
              }}
              onClick={() => add({ ...t, provider: name })}
            >
              <span className={`dot ${t.kind}`} />
              <span className="mono">{t.type.slice(t.type.indexOf("_") + 1)}</span>
              {t.kind === "data" && <span className="tag">data</span>}
            </button>
          </li>
        ))}
      </ul>
      {result && (
        <small className="hint">
          {result.total > result.types.length ? `${result.types.length} of ${result.total}. Search to narrow it down.` : result.total === 0 ? "Nothing matches." : ""}{" "}
          {ref.source} {result.version}
        </small>
      )}
    </>
  );
}

function AddModule() {
  const add = useAdd();
  const [source, setSource] = useState("");
  return (
    <form
      className="add-module"
      onSubmit={(e) => {
        e.preventDefault();
        const s = source.trim();
        if (!s) return;
        const words = s.split(/[?#]/)[0]!.replace(/\.git$/, "").split("/").filter((w) => doc.NAME.test(w));
        // Registry sources read namespace/name/provider.
        const name = /^[\w-]+\/[\w-]+\/[\w-]+$/.test(s) ? words[1] : words.pop();
        add({ kind: "module", type: "", source: s, name });
        setSource("");
      }}
    >
      <h3>Module</h3>
      <div className="row">
        <input aria-label="Module source" placeholder="./modules/network" value={source} spellCheck={false} onChange={(e) => setSource(e.target.value)} />
        <button>Add</button>
      </div>
    </form>
  );
}
