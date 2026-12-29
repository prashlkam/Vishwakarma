import { useState } from "react";
import { api } from "./api";
import { type Body, BodyEditor } from "./BodyEditor";
import { Code } from "./Code";
import * as doc from "./doc";
import { FetchSchema } from "./FetchSchema";
import { useNodeSchema } from "./schema";
import { allProblems, errorText, useStore } from "./store";
import type { Edge, Lifecycle, Node, NodeMode } from "./types.gen";
import { NameInput, TextInput, ValueEditor } from "./ValueEditor";
import { useShallow } from "zustand/react/shallow";

export function Inspector() {
  const selection = useStore((s) => s.selection);
  const pair = useStore((s) => s.pair);
  const node = useStore((s) => (s.selection.length === 1 ? doc.nodeById(s.project, s.selection[0]!) : undefined));
  if (node) return <NodeInspector key={node.id} node={node} />;
  if (selection.length > 1) return <ManyInspector ids={selection} />;
  if (pair) return <PairInspector key={`${pair.source} ${pair.target}`} {...pair} />;
  return null;
}

function NodeInspector({ node }: { node: Node }) {
  const { project, change, select, notify } = useStore.getState();
  const edges = useStore(useShallow((s) => (s.project.edges ?? []).filter((e) => e.source === node.id)));
  const problems = useStore(useShallow(allProblems)).filter((d) => d.nodeId === node.id);
  const schema = useNodeSchema(node);
  const update = (patch: Partial<Node>, key: string) => change((p) => doc.updateNode(p, node.id, patch), `${node.id}.${key}`);

  const connected: Record<string, React.ReactNode> = {};
  for (const e of edges.filter((e) => e.kind === "attribute")) {
    const name = e.sourceAttr ?? "";
    connected[name] ??= <Connections edges={edges.filter((x) => x.kind === "attribute" && x.sourceAttr === name)} />;
  }

  const convert = async (mode: NodeMode) => {
    const before = useStore.getState().project;
    try {
      const { project: after } = await api.convert(before, node.id, mode);
      if (useStore.getState().project === before) change(after);
    } catch (e) {
      notify(mode === "form" ? `This has to stay HCL: ${errorText(e)}.` : errorText(e), true);
    }
  };

  const remove = () => {
    const { project: now } = useStore.getState();
    const next = doc.removeNodes(now, [node.id]);
    change(next);
    if (doc.isMentioned(next, doc.address(node))) notify(`Something still refers to ${doc.address(node)}.`, true);
  };

  const raw = node.mode === "raw";
  const shownFields = new Set([...Object.keys(connected), ...Object.keys(node.attributes ?? {})]);
  const general = problems.filter((d) => raw || !d.field || !shownFields.has(d.field) && !isRequired(schema, d.field));

  return (
    <aside className="inspector" aria-label="Selected node">
      <header>
        <span className={`kind ${node.kind}`}>{node.kind}</span>
        <h2 className="mono">{node.kind === "module" ? node.name : node.type}</h2>
        <button className="icon" aria-label="Close" onClick={() => select([])}>×</button>
      </header>
      <div className="scroll">
        {general.map((d, i) => (
          <p key={i} className={`notice ${d.severity}`}>
            {d.field && <span className="mono">{d.field}: </span>}
            {d.message}
            {d.detail && <small>{d.detail}</small>}
          </p>
        ))}
        <div className="pairs">
          <label>Name</label>
          <NameInput
            label="Name"
            value={node.name}
            onRename={(name) => {
              const next = doc.renameNode(useStore.getState().project, node.id, name);
              if (typeof next === "string") return next;
              change(next);
              return null;
            }}
          />
          <label>File</label>
          <GroupPicker value={node.groupId} onChange={(groupId) => change((p) => assign(p, [node.id], groupId))} />
          {node.kind === "module" && (
            <>
              <label>Source</label>
              <TextInput label="Module source" mono placeholder="./modules/network" value={node.source ?? ""} parse={(t) => [t.trim()]} onChange={(source) => update({ source }, "source")} />
              {(node.version || doc.isRegistryModule(node.source ?? "")) && (
                <>
                  <label>Version</label>
                  <TextInput label="Module version" mono placeholder="~> 5.0" value={node.version ?? ""} parse={(t) => [t.trim() || undefined]} onChange={(version) => update({ version }, "version")} />
                </>
              )}
            </>
          )}
        </div>

        <div className="section-head">
          <h3>{raw ? "Body" : "Arguments"}</h3>
          <button className="link" onClick={() => void convert(raw ? "form" : "raw")}>
            {raw ? "Edit as a form" : "Edit as HCL"}
          </button>
        </div>
        {raw ? (
          <Code label="HCL body" value={node.raw ?? ""} onChange={(text) => update({ raw: text }, "raw")} />
        ) : (
          <>
            {schema.state === "missing" && <MissingSchema node={node} error={schema.error} fetchable={schema.fetchable} />}
            {schema.state !== "loading" && (
              <BodyEditor
                schema={schema.state === "ready" ? schema.schema.block : undefined}
                settable={schema.state === "ready" ? schema.schema.settable : undefined}
                body={node}
                noBlocks={node.kind === "module"}
                connected={connected}
                problems={problems}
                onChange={(body: Body, key) => update({ attributes: body.attributes, blocks: body.blocks }, key)}
              />
            )}
          </>
        )}
        <Behaviour node={node} dependencies={edges.filter((e) => e.kind === "depends_on")} />
        <footer>
          <button
            onClick={() => {
              const [next, ids] = doc.duplicateNodes(project, [node.id]);
              change(next);
              if (ids[0]) useStore.getState().show(ids[0]);
            }}
          >
            Duplicate
          </button>
          <button className="danger" onClick={remove}>Delete</button>
        </footer>
      </div>
    </aside>
  );
}

function isRequired(schema: ReturnType<typeof useNodeSchema>, field: string): boolean {
  return schema.state === "ready" && (schema.schema.block.attributes ?? []).some((a) => a.name === field && a.required === true);
}

function MissingSchema({ node, error, fetchable }: { node: Node; error: string; fetchable: boolean }) {
  const project = useStore((s) => s.project);
  if (!fetchable) return <p className="notice warning">{error}</p>;
  if (node.kind === "module") {
    const source = node.source ?? "";
    return (
      <FetchSchema
        key={`${source} ${node.version}`}
        module={{ source, version: node.version ?? "" }}
        onDone={(fetched) => {
          // Pin what was read, so that a later release cannot change what this means.
          if (fetched && !node.version) useStore.getState().change((p) => doc.updateNode(p, node.id, { version: doc.constraintFor(fetched) }));
        }}
      />
    );
  }
  const ref = doc.providerRef(project, doc.providerName(node));
  return <FetchSchema provider={ref.version ? `${ref.source}@${ref.version}` : ref.source} />;
}

/** The connections that set one argument. */
function Connections({ edges }: { edges: Edge[] }) {
  const { project, change, select } = useStore.getState();
  return (
    <div className="chips">
      {edges.map((e) => (
        <span className="chip" key={e.id}>
          <button className="mono" title="Show this connection" onClick={() => select([], { source: e.source, target: e.target })}>
            {doc.edgeText(project, e)}
          </button>
          <button className="icon" aria-label={`Disconnect ${doc.edgeText(project, e)}`} onClick={() => change((p) => doc.removeEdges(p, [e.id]))}>×</button>
        </span>
      ))}
    </div>
  );
}

function assign(p: ReturnType<typeof doc.emptyProject>, ids: string[], groupId: string | undefined) {
  return { ...p, nodes: p.nodes?.map((n) => (ids.includes(n.id) ? doc.compact({ ...n, groupId }) : n)) };
}

function GroupPicker({ value, onChange }: { value: string | undefined; onChange: (id: string | undefined) => void }) {
  const groups = useStore((s) => s.project.groups) ?? [];
  const [naming, setNaming] = useState(false);
  if (naming)
    return (
      <input
        autoFocus
        aria-label="Name of the new file"
        placeholder="network"
        onBlur={() => setNaming(false)}
        onKeyDown={(e) => {
          const name = e.currentTarget.value.trim().replace(/\.tf$/, "");
          if (e.key === "Escape") setNaming(false);
          if (e.key !== "Enter" || !name) return;
          const { project, change } = useStore.getState();
          const existing = project.groups?.find((g) => doc.groupFile(g) === doc.groupFile({ name }));
          const id = existing?.id ?? doc.newId(project, "g");
          if (!existing) change({ ...project, groups: [...(project.groups ?? []), { id, name }] });
          onChange(id);
          setNaming(false);
        }}
      />
    );
  return (
    <select aria-label="File" value={value ?? ""} onChange={(e) => (e.target.value === "+" ? setNaming(true) : onChange(e.target.value || undefined))}>
      <option value="">main.tf</option>
      {groups.map((g) => (
        <option key={g.id} value={g.id}>{doc.groupFile(g)}</option>
      ))}
      <option value="+">New file…</option>
    </select>
  );
}

const lines = (text: string) => text.split(",").map((s) => s.trim()).filter(Boolean);

/** Meta-arguments: what terraform does with the block, whatever its type. */
function Behaviour({ node, dependencies }: { node: Node; dependencies: Edge[] }) {
  const { change } = useStore.getState();
  const project = useStore((s) => s.project);
  const meta = node.meta ?? {};
  const update = (patch: Partial<typeof meta>, key: string) => change((p) => doc.updateMeta(p, node.id, patch), `${node.id}.meta.${key}`);
  const life = meta.lifecycle ?? {};
  const setLife = (patch: Partial<Lifecycle>) => {
    const next = doc.compact({ ...life, ...patch });
    update({ lifecycle: Object.keys(next).length ? next : undefined }, "lifecycle");
  };
  const repeat = meta.forEach ? "forEach" : meta.count ? "count" : "";
  const choices = node.kind === "module" ? [] : doc.providerChoices(project, node);
  const used = repeat || dependencies.length || meta.dependsOn?.length || meta.lifecycle || meta.provider || node.comment;

  return (
    <details className="behaviour" open={Boolean(used)}>
      <summary>Behaviour</summary>
      <div className="pairs">
        <label>Repeat</label>
        <div>
          <select
            aria-label="Repeat"
            value={repeat}
            onChange={(e) =>
              update(
                {
                  count: e.target.value === "count" ? doc.literal(2) : undefined,
                  forEach: e.target.value === "forEach" ? doc.expression('toset(["a", "b"])') : undefined,
                },
                "repeat",
              )
            }
          >
            <option value="">Once</option>
            <option value="count">A number of times (count)</option>
            <option value="forEach">For each item (for_each)</option>
          </select>
          {repeat === "count" && <ValueEditor label="count" type={{ kind: "number" }} value={meta.count} onChange={(v) => update({ count: v ?? { kind: "unset" } }, "count")} />}
          {repeat === "forEach" && <ValueEditor label="for_each" type={{ kind: "object" }} value={meta.forEach} onChange={(v) => update({ forEach: v ?? { kind: "unset" } }, "forEach")} />}
        </div>
        {(choices.length > 0 || meta.provider) && (
          <>
            <label>Provider</label>
            <select aria-label="Provider" value={meta.provider ?? ""} onChange={(e) => update({ provider: e.target.value || undefined }, "provider")}>
              <option value="">Default</option>
              {meta.provider && !choices.includes(meta.provider) && <option>{meta.provider}</option>}
              {choices.map((c) => <option key={c}>{c}</option>)}
            </select>
          </>
        )}
        <label>Depends on</label>
        <div>
          {dependencies.length > 0 ? <Connections edges={dependencies} /> : !meta.dependsOn?.length && <span className="hint">Only what it refers to</span>}
          {meta.dependsOn?.map((id) => (
            <span className="chip" key={id}>
              <span className="mono">{doc.nodeById(project, id) ? doc.address(doc.nodeById(project, id)!) : id}</span>
              <button className="icon" aria-label="Remove dependency" onClick={() => update({ dependsOn: meta.dependsOn?.filter((d) => d !== id) }, "")}>×</button>
            </span>
          ))}
        </div>
        {node.kind !== "module" && (
          <>
            <label>Lifecycle</label>
            <div className="checks">
              <label><input type="checkbox" checked={life.preventDestroy ?? false} onChange={(e) => setLife({ preventDestroy: e.target.checked || undefined })} /> Refuse to destroy it</label>
              <label><input type="checkbox" checked={life.createBeforeDestroy ?? false} onChange={(e) => setLife({ createBeforeDestroy: e.target.checked || undefined })} /> Create a replacement first</label>
              <TextInput label="Ignore changes to" mono placeholder="Ignore changes to: tags, ami" value={(life.ignoreChanges ?? []).join(", ")} parse={(t) => [lines(t)]} onChange={(l) => setLife({ ignoreChanges: l.length ? l : undefined })} />
              <TextInput label="Replace when these change" mono placeholder="Replace when these change" value={(life.replaceTriggeredBy ?? []).join(", ")} parse={(t) => [lines(t)]} onChange={(l) => setLife({ replaceTriggeredBy: l.length ? l : undefined })} />
            </div>
          </>
        )}
        <label>Comment</label>
        <textarea aria-label="Comment" rows={2} placeholder="Written above the block" value={node.comment ?? ""} onChange={(e) => change((p) => doc.updateNode(p, node.id, { comment: e.target.value || undefined }), `${node.id}.comment`)} />
      </div>
    </details>
  );
}

function ManyInspector({ ids }: { ids: string[] }) {
  const { change, select } = useStore.getState();
  const groups = useStore(useShallow((s) => [...new Set(ids.map((id) => doc.nodeById(s.project, id)?.groupId))]));
  return (
    <aside className="inspector" aria-label="Selected nodes">
      <header>
        <h2>{ids.length} nodes</h2>
        <button className="icon" aria-label="Close" onClick={() => select([])}>×</button>
      </header>
      <div className="scroll">
        <div className="pairs">
          <label>File</label>
          <GroupPicker value={groups.length === 1 ? groups[0] : undefined} onChange={(g) => change((p) => assign(p, ids, g))} />
        </div>
        <footer>
          <button onClick={() => change((p) => doc.duplicateNodes(p, ids)[0])}>Duplicate</button>
          <button className="danger" onClick={() => change((p) => doc.removeNodes(p, ids))}>Delete</button>
        </footer>
      </div>
    </aside>
  );
}

/** Every connection from one node to another. */
function PairInspector({ source, target }: { source: string; target: string }) {
  const { change, select, open } = useStore.getState();
  const project = useStore((s) => s.project);
  const problems = useStore(useShallow(allProblems));
  const a = doc.nodeById(project, source);
  const b = doc.nodeById(project, target);
  if (!a || !b) return null;
  const edges = (project.edges ?? []).filter((e) => e.source === source && e.target === target);
  return (
    <aside className="inspector" aria-label="Selected connection">
      <header>
        <h2>Connection</h2>
        <button className="icon" aria-label="Close" onClick={() => select([])}>×</button>
      </header>
      <div className="scroll">
        <p>
          <button className="link mono" onClick={() => useStore.getState().show(source)}>{doc.address(a)}</button> uses{" "}
          <button className="link mono" onClick={() => useStore.getState().show(target)}>{doc.address(b)}</button>
        </p>
        {edges.map((e) => (
          <div className="block" key={e.id}>
            {problems.filter((d) => d.edgeId === e.id).map((d, i) => <p key={i} className={`notice ${d.severity}`}>{d.message}</p>)}
            {e.kind === "depends_on" ? (
              <p>Created after it (<span className="mono">depends_on</span>).</p>
            ) : (
              <div className="pairs">
                <label>Argument</label>
                <TextInput label="Argument" mono value={e.sourceAttr ?? ""} parse={(t) => [t.trim()]} onChange={(sourceAttr) => change((p) => doc.updateEdge(p, e.id, { sourceAttr }), `${e.id}.source`)} />
                <label>Takes</label>
                <TextInput label="Attribute" mono value={e.targetAttr ?? ""} parse={(t) => [t.trim()]} onChange={(targetAttr) => change((p) => doc.updateEdge(p, e.id, { targetAttr }), `${e.id}.target`)} />
                {(doc.repeats(b) || e.targetInstance) && (
                  <>
                    <label>Instance</label>
                    <InstanceInput source={a} target={b} value={e.targetInstance ?? ""} onChange={(v) => change((p) => doc.updateEdge(p, e.id, { targetInstance: v || undefined }), `${e.id}.instance`)} />
                  </>
                )}
              </div>
            )}
            <button className="danger" onClick={() => change((p) => doc.removeEdges(p, [e.id]))}>Remove</button>
          </div>
        ))}
        <button className="add" onClick={() => open({ kind: "connect", a: source, b: target })}>Add another connection</button>
      </div>
    </aside>
  );
}

/** Picks which instance of a repeated node to use. */
export function InstanceInput({ source, target, value, onChange }: { source: Node; target: Node; value: string; onChange: (v: string) => void }) {
  const options = ["*"];
  if (target.meta?.count) options.push("0", ...(source.meta?.count ? ["count.index"] : []));
  if (target.meta?.forEach) options.push(...(source.meta?.forEach ? ["each.key"] : []));
  return (
    <>
      <TextInput label="Instance" mono list="instances" placeholder={target.meta?.forEach ? '"key" or * for all' : "0 or * for all"} value={value} parse={(t) => [t.trim()]} onChange={onChange} />
      <datalist id="instances">{options.map((o) => <option key={o} value={o}>{o === "*" ? "every instance" : undefined}</option>)}</datalist>
    </>
  );
}
