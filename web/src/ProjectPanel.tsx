import { type ReactNode, useState } from "react";
import { BodyEditor } from "./BodyEditor";
import { Code } from "./Code";
import * as doc from "./doc";
import { FetchSchema } from "./FetchSchema";
import { useProviderSchema } from "./schema";
import { useStore } from "./store";
import type { ProviderConfig } from "./types.gen";
import { NameInput, TextInput, ValueEditor } from "./ValueEditor";

const edit = (index: number) => <T,>(list: T[] | undefined, patch: Partial<T>) =>
  list?.map((x, i) => (i === index ? doc.compact({ ...x, ...patch } as object) as T : x));
const without = <T,>(list: T[] | undefined, index: number) => list?.filter((_, i) => i !== index);

/** Everything in the project that is not a node. */
export function ProjectPanel() {
  const p = useStore((s) => s.project);
  const { change, notify } = useStore.getState();

  const rename = (list: "variables" | "locals" | "outputs", i: number) => (name: string) => {
    const next = doc.renameEntry(useStore.getState().project, list, i, name);
    if (typeof next === "string") return next;
    change(next);
    return null;
  };
  const remove = (list: "variables" | "locals" | "outputs", i: number, address?: string) => {
    const next = { ...p, [list]: without<object>(p[list], i) };
    change(next);
    if (address && doc.isMentioned(next, address)) notify(`Something still refers to ${address}.`, true);
  };
  const fresh = (list: { name: string }[] | undefined, base: string) => doc.uniqueName(base, (n) => list?.some((x) => x.name === n) ?? false);

  return (
    <div className="project-panel">
      <Section title="Variables" count={p.variables?.length} onAdd={() => change({ ...p, variables: [...(p.variables ?? []), { name: fresh(p.variables, "variable"), type: "string" }] })}>
        {p.variables?.map((v, i) => {
          const set = (patch: Partial<typeof v>, key: string) => change((q) => ({ ...q, variables: edit(i)(q.variables, patch) }), `variable.${i}.${key}`);
          return (
            <Item key={i} title={v.name} hint={v.type} onRemove={() => remove("variables", i, `var.${v.name}`)}>
              <label>Name</label>
              <NameInput label="Variable name" value={v.name} onRename={rename("variables", i)} />
              <label>Type</label>
              <TextInput label="Variable type" mono list="types" value={v.type ?? ""} parse={(t) => [t.trim() || undefined]} onChange={(type) => set({ type }, "type")} />
              <label>Default</label>
              <ValueEditor label="Variable default" value={v.default} type={simpleType(v.type)} onChange={(value) => set({ default: value }, "default")} />
              <label>Description</label>
              <TextInput label="Variable description" value={v.description ?? ""} parse={(t) => [t || undefined]} onChange={(description) => set({ description }, "description")} />
              <label>Sensitive</label>
              <input type="checkbox" aria-label="Sensitive" checked={v.sensitive ?? false} onChange={(e) => set({ sensitive: e.target.checked || undefined }, "sensitive")} />
            </Item>
          );
        })}
      </Section>

      <Section title="Locals" count={p.locals?.length} onAdd={() => change({ ...p, locals: [...(p.locals ?? []), { name: fresh(p.locals, "local"), value: doc.literal("") }] })}>
        {p.locals?.map((l, i) => (
          <Item key={i} title={l.name} onRemove={() => remove("locals", i, `local.${l.name}`)}>
            <label>Name</label>
            <NameInput label="Local name" value={l.name} onRename={rename("locals", i)} />
            <label>Value</label>
            <ValueEditor label="Local value" value={l.value} onChange={(v) => change((q) => ({ ...q, locals: edit(i)(q.locals, { value: v ?? { kind: "unset" } }) }), `local.${i}`)} />
          </Item>
        ))}
      </Section>

      <Section title="Outputs" count={p.outputs?.length} onAdd={() => change({ ...p, outputs: [...(p.outputs ?? []), { name: fresh(p.outputs, "output"), value: { kind: "unset" } }] })}>
        {p.outputs?.map((o, i) => {
          const set = (patch: Partial<typeof o>, key: string) => change((q) => ({ ...q, outputs: edit(i)(q.outputs, patch) }), `output.${i}.${key}`);
          return (
            <Item key={i} title={o.name} onRemove={() => remove("outputs", i)}>
              <label>Name</label>
              <NameInput label="Output name" value={o.name} onRename={rename("outputs", i)} />
              <label>Value</label>
              <ValueEditor label="Output value" value={o.value} type={{ kind: "object" }} onChange={(v) => set({ value: v ?? { kind: "unset" } }, "value")} />
              <label>Description</label>
              <TextInput label="Output description" value={o.description ?? ""} parse={(t) => [t || undefined]} onChange={(description) => set({ description }, "description")} />
              <label>Sensitive</label>
              <input type="checkbox" aria-label="Sensitive" checked={o.sensitive ?? false} onChange={(e) => set({ sensitive: e.target.checked || undefined }, "sensitive")} />
            </Item>
          );
        })}
      </Section>

      <Section title="Files" count={(p.groups?.length ?? 0) + 1} onAdd={() => change({ ...p, groups: [...(p.groups ?? []), { id: doc.newId(p, "g"), name: fresh(p.groups, "network") }] })}>
        <p className="hint">Nodes go to main.tf unless they are put in another file.</p>
        {p.groups?.map((g, i) => (
          <Item key={g.id} title={doc.groupFile(g)} hint={`${p.nodes?.filter((n) => n.groupId === g.id).length ?? 0} nodes`} onRemove={() => change((q) => doc.removeGroup(q, g.id))}>
            <label>Name</label>
            <TextInput label="Group name" value={g.name} parse={(t) => (t.trim() ? [t] : "Enter a name.")} onChange={(name) => change((q) => ({ ...q, groups: edit(i)(q.groups, { name }) }), `group.${i}`)} />
            <label>File</label>
            <TextInput label="File name" mono placeholder={doc.groupFile({ name: g.name })} value={g.file ?? ""} parse={(t) => [t.trim() || undefined]} onChange={(file) => change((q) => ({ ...q, groups: edit(i)(q.groups, { file }) }), `group.${i}.file`)} />
          </Item>
        ))}
      </Section>

      <Section title="Providers" count={p.providers?.length} onAdd={() => change((q) => doc.addProvider(q, { name: q.providers?.[0]?.name ?? "aws", ...(q.providers?.length ? { alias: "other" } : { source: "hashicorp/aws" }) }))}>
        {p.providers?.map((c, i) => <Provider key={i} index={i} config={c} />)}
      </Section>

      <Section title="Terraform">
        <Settings />
      </Section>

      <Section title="Other blocks" count={p.extras?.length} onAdd={() => change({ ...p, extras: [...(p.extras ?? []), { id: doc.newId(p, "x"), hcl: 'moved {\n  from = aws_vpc.old\n  to   = aws_vpc.main\n}' }] })}>
        <p className="hint">Blocks written out as they are, such as moved, check or import.</p>
        {p.extras?.map((x, i) => (
          <Item key={x.id} title={/^\s*(?:#.*\n\s*)*([^\n{]+)/.exec(x.hcl)?.[1]?.trim() ?? "block"} hint={x.file} wide onRemove={() => change({ ...p, extras: without(p.extras, i) })}>
            <Code label="Block" value={x.hcl} onChange={(hcl) => change((q) => ({ ...q, extras: edit(i)(q.extras, { hcl }) }), `extra.${x.id}`)} />
          </Item>
        ))}
      </Section>
    </div>
  );
}

/** Lets the default of a simply typed variable use the matching editor. */
function simpleType(type: string | undefined) {
  switch (type) {
    case "string":
    case "number":
    case "bool":
      return { kind: type } as const;
    case "list(string)":
    case "set(string)":
      return { kind: "list", elementType: { kind: "string" } } as const;
    case "map(string)":
      return { kind: "map", elementType: { kind: "string" } } as const;
    default:
      return undefined;
  }
}

function Provider({ index, config }: { index: number; config: ProviderConfig }) {
  const { change } = useStore.getState();
  const ref = doc.providerRef(useStore((s) => s.project), config.name);
  const schema = useProviderSchema(ref);
  const set = (patch: Partial<ProviderConfig>, key: string) => change((q) => ({ ...q, providers: edit(index)(q.providers, patch) }), `provider.${index}.${key}`);
  return (
    <Item title={config.alias ? `${config.name}.${config.alias}` : config.name} hint={config.version} wide onRemove={() => change((q) => ({ ...q, providers: without(q.providers, index) }))}>
      <div className="pairs">
        <label>Name</label>
        <TextInput label="Provider name" mono value={config.name} parse={(t) => (doc.NAME.test(t) ? [t] : "Enter a name.")} onChange={(name) => set({ name }, "name")} />
        <label>Source</label>
        <TextInput label="Provider source" mono placeholder={ref.source} value={config.source ?? ""} parse={(t) => [t.trim() || undefined]} onChange={(source) => set({ source }, "source")} />
        <label>Version</label>
        <TextInput label="Provider version" mono placeholder="~> 6.0" value={config.version ?? ""} parse={(t) => [t.trim() || undefined]} onChange={(version) => set({ version }, "version")} />
        <label>Alias</label>
        <TextInput label="Provider alias" mono value={config.alias ?? ""} parse={(t) => [t.trim() || undefined]} onChange={(alias) => set({ alias }, "alias")} />
      </div>
      {schema.state === "missing" && <FetchSchema provider={ref.version ? `${ref.source}@${ref.version}` : ref.source} />}
      {schema.state !== "loading" && (
        <BodyEditor
          schema={schema.state === "ready" ? schema.schema.block : undefined}
          settable={schema.state === "ready" ? schema.schema.settable : undefined}
          body={{ attributes: config.config, blocks: config.blocks }}
          hide={["alias", "version"]}
          onChange={(body, key) => set({ config: body.attributes, blocks: body.blocks }, key)}
        />
      )}
    </Item>
  );
}

const BACKENDS = ["s3", "gcs", "azurerm", "remote", "http", "consul", "kubernetes", "pg", "local"];

function Settings() {
  const terraform = useStore((s) => s.project.terraform);
  const { change } = useStore.getState();
  const set = (patch: Partial<typeof terraform>, key: string) => change((p) => ({ ...p, terraform: doc.compact({ ...p.terraform, ...patch }) }), `terraform.${key}`);
  const backend = terraform.backend;
  return (
    <>
      <div className="pairs">
        <label>Version</label>
        <TextInput label="Required Terraform version" mono placeholder=">= 1.5.0" value={terraform.requiredVersion ?? ""} parse={(t) => [t.trim() || undefined]} onChange={(requiredVersion) => set({ requiredVersion }, "version")} />
        <label>State</label>
        <select aria-label="State backend" value={backend?.type ?? ""} onChange={(e) => set({ backend: e.target.value ? { type: e.target.value } : undefined }, "")}>
          <option value="">Default (local file)</option>
          {[...new Set([...BACKENDS, ...(backend ? [backend.type] : [])])].map((b) => <option key={b}>{b}</option>)}
        </select>
      </div>
      {backend && (
        <BodyEditor schema={undefined} body={{ attributes: backend.config }} onChange={(body, key) => set({ backend: doc.compact({ ...backend, config: body.attributes }) }, key)} />
      )}
    </>
  );
}

function Section({ title, count, onAdd, children }: { title: string; count?: number; onAdd?: () => void; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  return (
    <details className="section" open={open} onToggle={(e) => e.target === e.currentTarget && setOpen(e.currentTarget.open)}>
      <summary>
        {title}
        {count ? <span className="count">{count}</span> : null}
        {onAdd && (
          <button
            className="icon"
            aria-label={`Add to ${title}`}
            title="Add"
            onClick={(e) => {
              e.preventDefault();
              setOpen(true);
              onAdd();
            }}
          >
            +
          </button>
        )}
      </summary>
      {open && children}
    </details>
  );
}

function Item({ title, hint, wide, onRemove, children }: { title: string; hint?: string; wide?: boolean; onRemove: () => void; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  return (
    <details className="item" onToggle={(e) => e.target === e.currentTarget && setOpen(e.currentTarget.open)}>
      <summary>
        <span className="mono">{title}</span>
        <span className="hint">{hint}</span>
        <button
          className="icon"
          aria-label={`Remove ${title}`}
          title="Remove"
          onClick={(e) => {
            e.preventDefault();
            onRemove();
          }}
        >
          ×
        </button>
      </summary>
      {open && <div className={wide ? undefined : "pairs"}>{children}</div>}
    </details>
  );
}
