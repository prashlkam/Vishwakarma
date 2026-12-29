import { type ReactNode, useEffect, useRef, useState } from "react";
import { api, ApiError } from "./api";
import * as doc from "./doc";
import { InstanceInput } from "./Inspector";
import { useNodeSchema } from "./schema";
import { errorText, useStore } from "./store";
import type { Change, ExportResponse, Node, Note, Status, SuggestResponse, Suggestion } from "./types.gen";

export function Dialogs() {
  const dialog = useStore((s) => s.dialog);
  switch (dialog?.kind) {
    case "connect":
      return <Connect key={`${dialog.a} ${dialog.b}`} a={dialog.a} b={dialog.b} />;
    case "export":
      return <Export />;
    case "conflict":
      return <Conflict revision={dialog.revision} />;
    case "imported":
      return <Imported notes={dialog.notes} />;
    default:
      return null;
  }
}

const close = () => useStore.getState().open(null);

function Modal({ title, wide, children }: { title: string; wide?: boolean; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null);
  useEffect(() => ref.current?.showModal(), []);
  return (
    <dialog ref={ref} className={wide ? "wide" : undefined} onClose={close} aria-label={title}>
      <h2>{title}</h2>
      {children}
    </dialog>
  );
}

/** Asks how two nodes are connected. Nothing is connected without an answer. */
function Connect({ a, b }: { a: string; b: string }) {
  const project = useStore((s) => s.project);
  const na = doc.nodeById(project, a);
  const nb = doc.nodeById(project, b);
  const [result, setResult] = useState<SuggestResponse | null>(null);
  const [choice, setChoice] = useState<string>("");
  // For a connection that was not suggested.
  const [source, setSource] = useState(b);
  const [argument, setArgument] = useState("");
  const [typedAttribute, setAttribute] = useState<string | null>(null);
  const [instance, setInstance] = useState<string | null>(null);

  useEffect(() => {
    const { project: p } = useStore.getState();
    void api.suggest(p, a, b).then(
      (r) => {
        const usable = r.suggestions.filter((s) => doc.nodeById(p, s.source)?.mode !== "raw");
        setResult({ ...r, suggestions: usable });
        setChoice(usable.length === 0 ? "custom" : r.ambiguous ? "" : "0");
        if (usable[0]) setSource(usable[0].source);
      },
      () => {
        setResult({ suggestions: [], ambiguous: false });
        setChoice("custom");
      },
    );
  }, [a, b]);

  // Enter should accept the choice, not whatever could be focused before it loaded.
  const choices = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (result) (choices.current?.querySelector<HTMLInputElement>("input:checked") ?? choices.current?.querySelector("input"))?.focus();
  }, [result]);

  const suggestion: Suggestion | undefined = result?.suggestions[Number(choice)];
  const from = doc.nodeById(project, suggestion?.source ?? source);
  const to = from?.id === a ? nb : na;
  const schema = useNodeSchema(from);
  const targetSchema = useNodeSchema(to);
  if (!na || !nb || !from || !to) return null;

  const order = choice === "order";
  // Modules return whatever outputs they declare, so there is nothing to assume.
  const attribute = typedAttribute ?? (to.kind === "module" ? "" : "id");
  const sourceAttr = suggestion?.sourceAttr ?? argument.trim();
  const targetAttr = suggestion?.targetAttr ?? attribute.trim();
  const type = schema.state === "ready" ? schema.schema.block.attributes?.find((x) => x.name === sourceAttr)?.type?.kind : undefined;
  const list = suggestion?.list ?? (type === "list" || type === "set");
  const pick = instance ?? guessInstance(from, to, list);
  const needsInstance = !order && doc.repeats(to);
  const raw = from.mode === "raw";
  const ready = choice !== "" && (order || (!raw && sourceAttr !== "" && targetAttr !== "" && (!needsInstance || pick !== "")));
  const replaced = !order && from.attributes?.[sourceAttr];

  const text = (s: Suggestion) => {
    const [x, y] = [doc.nodeById(project, s.source)!, doc.nodeById(project, s.target)!];
    return <span className="mono">{doc.address(x)}.<b>{s.sourceAttr}</b> = {doc.address(y)}.{s.targetAttr}</span>;
  };

  return (
    <Modal title="Connect">
      <form
        onSubmit={(e) => {
          e.preventDefault();
          if (!ready) return;
          const { change, select } = useStore.getState();
          change((p) =>
            doc.addEdge(
              p,
              order
                ? { source: from.id, target: to.id, kind: "depends_on" }
                : { source: from.id, target: to.id, kind: "attribute", sourceAttr, targetAttr, targetInstance: needsInstance ? pick : undefined },
            ),
          );
          close();
          select([], { source: from.id, target: to.id });
        }}
      >
        {!result && <progress aria-label="Looking for connections" />}
        {result && (
          <div className="choices" ref={choices} role="radiogroup" aria-label="How to connect them">
            {result.suggestions.length > 1 && result.ambiguous && <p className="hint">Several fit. Pick the one you mean.</p>}
            {result.suggestions.slice(0, 12).map((s, i) => (
              <label key={i}>
                <input type="radio" name="choice" checked={choice === String(i)} onChange={() => setChoice(String(i))} />
                {text(s)}
                {s.required && <span className="tag required">required</span>}
              </label>
            ))}
            <label><input type="radio" name="choice" checked={choice === "custom"} onChange={() => setChoice("custom")} /> Another argument</label>
            <label><input type="radio" name="choice" checked={order} onChange={() => setChoice("order")} /> Only the order they are created in</label>
          </div>
        )}
        {(choice === "custom" || order) && (
          <div className="pairs">
            <label>{order ? "Create" : "On"}</label>
            <select aria-label="Node that uses the other" value={from.id} onChange={(e) => setSource(e.target.value)}>
              <option value={a}>{doc.address(na)}</option>
              <option value={b}>{doc.address(nb)}</option>
            </select>
            {order ? (
              <>
                <label>after</label>
                <span className="mono">{doc.address(to)}</span>
              </>
            ) : raw ? (
              <p className="notice warning span">This node is written as HCL. Refer to <span className="mono">{doc.address(to)}</span> in its body instead.</p>
            ) : (
              <>
                <label>set</label>
                <input className="mono" autoFocus aria-label="Argument" list="connect-arguments" placeholder="subnet_id" value={argument} onChange={(e) => setArgument(e.target.value)} />
                <label>to</label>
                <span className="row">
                  <span className="mono">{doc.address(to)}.</span>
                  <input className="mono" aria-label="Attribute" placeholder={to.kind === "module" ? "output name" : undefined} list="connect-attributes" value={attribute} onChange={(e) => setAttribute(e.target.value)} />
                </span>
                <datalist id="connect-arguments">{schema.state === "ready" && schema.schema.settable.map((n) => <option key={n} value={n} />)}</datalist>
                <datalist id="connect-attributes">{targetSchema.state === "ready" && (to.kind === "module" ? targetSchema.schema.outputs : targetSchema.schema.block.attributes)?.map((x) => <option key={x.name} value={x.name} />)}</datalist>
              </>
            )}
          </div>
        )}
        {needsInstance && choice !== "" && !raw && (
          <div className="pairs">
            <label>Instance</label>
            <InstanceInput source={from} target={to} value={pick} onChange={setInstance} />
          </div>
        )}
        {replaced && <p className="notice warning">This replaces the current value, <span className="mono">{doc.valueText(replaced)}</span>.</p>}
        <footer>
          <button type="button" onClick={close}>Cancel</button>
          <button className="primary" disabled={!ready}>Connect</button>
        </footer>
      </form>
    </Modal>
  );
}

/** The instance that is almost certainly meant, or nothing if there is none. */
function guessInstance(from: Node, to: Node, list: boolean): string {
  if (!doc.repeats(to)) return "";
  if (list) return "*";
  if (to.meta?.count && from.meta?.count) return "count.index";
  if (to.meta?.forEach && from.meta?.forEach) return "each.key";
  return "";
}

const EXPLAIN: Record<Status, string> = {
  new: "new",
  unchanged: "unchanged",
  changed: "will be updated",
  edited: "edited by hand",
  stale: "will be deleted: no longer part of the project",
  "stale-edited": "will be deleted: no longer part of the project, but edited by hand or imported",
};

function Export() {
  const dir = useStore((s) => s.status?.dir);
  const [plan, setPlan] = useState<ExportResponse | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [confirmed, setConfirmed] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  useEffect(() => void api.diff(useStore.getState().project).then(setPlan, (e: unknown) => setError(errorText(e))), []);

  const changes = plan?.changes.filter((c) => c.status !== "unchanged") ?? [];
  const waiting = changes.filter((c) => c.needsConfirm && confirmed[c.name] !== c.diskHash);
  const write = async () => {
    setBusy(true);
    try {
      await api.export(useStore.getState().project, confirmed);
      useStore.getState().notify(`Wrote ${changes.length} ${changes.length === 1 ? "file" : "files"} to ${dir}.`);
      close();
    } catch (e) {
      // A file was edited while this was open: show it as it is now.
      if (e instanceof ApiError && e.status === 409) setPlan(e.body as ExportResponse);
      setError(e instanceof ApiError && e.status === 409 ? "A file changed in the meantime. Check it again." : errorText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal title="Export" wide>
      <p className="hint mono">{dir}</p>
      {error && <p className="notice error">{error}</p>}
      {!plan && !error && <progress aria-label="Comparing files" />}
      {plan && changes.length === 0 && <p>The files are already up to date.</p>}
      <div className="changes">
        {changes.map((c) => (
          <FileChange
            key={c.name}
            change={c}
            confirmed={confirmed[c.name] === c.diskHash}
            onConfirm={(yes) => setConfirmed(doc.withEntry(confirmed, c.name, yes ? c.diskHash : undefined) ?? {})}
          />
        ))}
      </div>
      <footer>
        {waiting.length > 0 && <span className="hint">Confirm the files that were edited by hand first.</span>}
        <button onClick={close}>{changes.length ? "Cancel" : "Close"}</button>
        {changes.length > 0 && <button className="primary" disabled={busy || waiting.length > 0} onClick={() => void write()}>Write files</button>}
      </footer>
    </Modal>
  );
}

function FileChange({ change, confirmed, onConfirm }: { change: Change; confirmed: boolean; onConfirm: (yes: boolean) => void }) {
  return (
    <details open={change.needsConfirm} className="block">
      <summary>
        <span className="mono">{change.name}</span>
        <span className={change.needsConfirm ? "tag required" : "tag"}>{EXPLAIN[change.status]}</span>
      </summary>
      <pre className="diff">
        {change.diff?.split("\n").slice(2, -1).map((line, i) => (
          <span key={i} className={line[0] === "+" ? "plus" : line[0] === "-" ? "minus" : line[0] === "@" ? "at" : undefined}>{line}{"\n"}</span>
        ))}
      </pre>
      {change.needsConfirm && (
        <label className="confirm">
          <input type="checkbox" checked={confirmed} onChange={(e) => onConfirm(e.target.checked)} />
          {change.status === "stale-edited" ? "Delete this file" : "Replace this file and lose what was edited in it"}
        </label>
      )}
    </details>
  );
}

function Conflict({ revision }: { revision: string }) {
  const { load, save } = useStore.getState();
  const path = useStore((s) => s.status?.projectPath);
  return (
    <Modal title="The project changed on disk">
      <p>Something else changed <span className="mono">{path}</span> since you opened it, so it was not saved.</p>
      <footer>
        <button onClick={close}>Not now</button>
        <button className="danger" onClick={() => void load()}>Discard my changes</button>
        <button className="danger" onClick={() => void save(revision)}>Replace the file</button>
      </footer>
    </Modal>
  );
}

function Imported({ notes }: { notes: Note[] }) {
  const count = useStore((s) => s.project.nodes?.length ?? 0);
  return (
    <Modal title="Imported">
      <p>{count} nodes. Your .tf files were not changed. Save the project to keep it.</p>
      {notes.length > 0 && (
        <>
          <p>These did not carry over completely:</p>
          <ul className="notes">
            {notes.map((n, i) => <li key={i}><span className="mono">{n.file}{n.line ? `:${n.line}` : ""}</span> {n.message}</li>)}
          </ul>
        </>
      )}
      <footer><button className="primary" onClick={close}>Continue</button></footer>
    </Modal>
  );
}
