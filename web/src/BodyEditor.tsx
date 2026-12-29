import { type ReactNode, useState } from "react";
import { compact, withEntry } from "./doc";
import type { Block, Diagnostic, SchemaAttribute, SchemaBlock, SchemaBlockType, Value } from "./types.gen";
import { typeText, ValueEditor } from "./ValueEditor";

export type Body = Pick<Block, "attributes" | "blocks">;

interface Props {
  /** Undefined when there is no schema: any argument can then be typed in. */
  schema: SchemaBlock | undefined;
  /** Order to offer arguments in, where the server gave one. */
  settable?: string[];
  body: Body;
  onChange: (body: Body, key: string) => void;
  /** Arguments that are set by connections, and what to show for them. */
  connected?: Record<string, ReactNode>;
  problems?: Diagnostic[];
  /** Arguments edited elsewhere. */
  hide?: string[];
  /** Set for a module: its arguments are never written as blocks. */
  noBlocks?: boolean;
}

/**
 * Some providers describe what everyone writes as blocks, such as ingress in
 * aws_security_group, as an argument holding a list of objects. Terraform
 * accepts both ways of writing those, and blocks do not have to spell out every
 * field.
 */
export function writtenAsBlock(a: SchemaAttribute): SchemaBlockType | null {
  const { type } = a;
  if (!a.optional || (type?.kind !== "list" && type?.kind !== "set") || type.elementType?.kind !== "object") return null;
  const fields = Object.entries(type.elementType.attributeTypes ?? {}).sort(([x], [y]) => x.localeCompare(y));
  return {
    name: a.name,
    nestingMode: type.kind,
    block: { description: a.description, attributes: fields.map(([name, t]) => ({ name, type: t, optional: true })) },
  };
}

/** Edits arguments and nested blocks, to any depth. */
export function BodyEditor({ schema, settable, body, onChange, connected = {}, problems = [], hide = [], noBlocks = false }: Props) {
  const [opened, setOpened] = useState<string[]>([]);
  const attributes = new Map((schema?.attributes ?? []).map((a) => [a.name, a]));
  const blockTypes = new Map((schema?.blockTypes ?? []).map((b) => [b.name, b]));
  for (const a of attributes.values()) {
    const block = !noBlocks && body.attributes?.[a.name] === undefined && connected[a.name] === undefined && writtenAsBlock(a);
    if (block) blockTypes.set(a.name, block);
  }
  const offered = (settable ?? [...attributes.values()].filter((a) => a.required || a.optional).map((a) => a.name)).filter(
    (n) => !blockTypes.has(n),
  );

  const isShown = (name: string) =>
    !blockTypes.has(name) && !hide.includes(name) &&
    (attributes.get(name)?.required || body.attributes?.[name] !== undefined || connected[name] !== undefined || opened.includes(name));
  const known = offered.filter(isShown);
  const others = [...new Set([...Object.keys(body.attributes ?? {}), ...Object.keys(connected), ...opened])].filter(
    (n) => isShown(n) && !known.includes(n) && !blockTypes.has(n) && body.blocks?.[n] === undefined,
  );
  const names = [...known.filter((n) => attributes.get(n)?.required), ...known.filter((n) => !attributes.get(n)?.required), ...others];

  const shownBlocks = [
    ...new Set([
      ...[...blockTypes.values()].filter((b) => (b.minItems ?? 0) > 0).map((b) => b.name),
      ...Object.keys(body.blocks ?? {}),
    ]),
  ];

  const setAttribute = (name: string, v: Value | undefined) => {
    // Keep the field on screen after it was emptied.
    if (v === undefined && !opened.includes(name)) setOpened([...opened, name]);
    onChange(compact({ ...body, attributes: withEntry(body.attributes, name, v) }), `attributes.${name}`);
  };
  const setBlocks = (type: string, list: Block[], key: string) =>
    onChange(compact({ ...body, blocks: withEntry(body.blocks, type, list.length ? list : undefined) }), key);

  return (
    <div className="body-editor">
      {names.map((name) => (
        <Field
          key={name}
          name={name}
          schema={attributes.get(name)}
          unknown={schema !== undefined && !attributes.has(name)}
          problems={problems.filter((d) => d.field === name)}
          onRemove={
            attributes.get(name)?.required || connected[name] !== undefined
              ? undefined
              : () => {
                  setOpened(opened.filter((n) => n !== name));
                  if (body.attributes?.[name] !== undefined)
                    onChange(compact({ ...body, attributes: withEntry(body.attributes, name, undefined) }), "");
                }
          }
        >
          {connected[name] ?? (
            <ValueEditor label={name} type={attributes.get(name)?.type} value={body.attributes?.[name]} onChange={(v) => setAttribute(name, v)} />
          )}
        </Field>
      ))}
      {shownBlocks.map((type) => (
        <BlockList
          key={type}
          type={type}
          schema={blockTypes.get(type)}
          list={body.blocks?.[type] ?? []}
          onChange={(list, key) => setBlocks(type, list, key)}
        />
      ))}
      <AddArgument
        strict={schema !== undefined}
        noBlocks={noBlocks}
        attributes={offered.filter((n) => !names.includes(n) && !hide.includes(n)).map((n) => attributes.get(n)!)}
        blocks={[...blockTypes.values()].filter((b) => !shownBlocks.includes(b.name))}
        onAttribute={(name) => setOpened([...opened, name])}
        onBlock={(name) => setBlocks(name, [...(body.blocks?.[name] ?? []), {}], "")}
      />
    </div>
  );
}

function Field({ name, schema, unknown, problems, onRemove, children }: { name: string; schema?: SchemaAttribute; unknown: boolean; problems: Diagnostic[]; onRemove?: () => void; children: ReactNode }) {
  return (
    <div className={problems.length ? "field bad" : "field"}>
      <div className="field-head">
        <span className="field-name mono" title={schema?.description}>
          {name}
        </span>
        {schema?.required && <span className="tag required">required</span>}
        {schema?.deprecated && <span className="tag">deprecated</span>}
        {unknown && <span className="tag">not in schema</span>}
        <span className="field-type">{typeText(schema?.type)}</span>
        {onRemove && (
          <button className="icon" aria-label={`Remove ${name}`} title="Remove" onClick={onRemove}>
            ×
          </button>
        )}
      </div>
      {children}
      {problems.map((d, i) => (
        <small key={i} className="error-text">
          {d.message}
        </small>
      ))}
    </div>
  );
}

function BlockList({ type, schema, list, onChange }: { type: string; schema?: SchemaBlockType; list: Block[]; onChange: (list: Block[], key: string) => void }) {
  const single = schema?.nestingMode === "single" || schema?.nestingMode === "group";
  const limit = single ? 1 : schema?.maxItems || Infinity;
  const replace = (i: number, body: Body, key: string) =>
    onChange(
      list.map((b, j) => (j === i ? compact({ labels: b.labels, ...body }) : b)),
      `${type}.${i}.${key}`,
    );
  return (
    <div className="blocks">
      {list.map((block, i) => (
        <details key={i} open className="block">
          <summary>
            <span className="mono">
              {type} {block.labels?.map((l) => `"${l}"`).join(" ")}
            </span>
            {list.length > 1 && <span className="hint">{i + 1}</span>}
            <button
              className="icon"
              aria-label={`Remove ${type} block`}
              title="Remove"
              onClick={(e) => {
                e.preventDefault();
                onChange(list.filter((_, j) => j !== i), "");
              }}
            >
              ×
            </button>
          </summary>
          <BodyEditor schema={schema?.block} body={block} onChange={(body, key) => replace(i, body, key)} />
        </details>
      ))}
      {list.length < limit && (
        <button className="link" onClick={() => onChange([...list, {}], "")}>
          Add {list.length ? "another " : ""}
          <span className="mono">{type}</span> block
          {(schema?.minItems ?? 0) > list.length && <span className="tag required">required</span>}
        </button>
      )}
    </div>
  );
}

function AddArgument({ strict, noBlocks, attributes, blocks, onAttribute, onBlock }: { strict: boolean; noBlocks: boolean; attributes: SchemaAttribute[]; blocks: SchemaBlockType[]; onAttribute: (name: string) => void; onBlock: (name: string) => void }) {
  const [query, setQuery] = useState<string | null>(null);
  if (strict && attributes.length + blocks.length === 0) return null;
  if (query === null)
    return (
      <button className="add" onClick={() => setQuery("")}>
        Add argument{strict && blocks.length > 0 ? " or block" : ""}
      </button>
    );
  const q = query.trim().toLowerCase().replaceAll(" ", "_");
  const rank = (name: string) => (name === q ? 0 : name.startsWith(q) ? 1 : 2);
  const options = [
    ...attributes.map((a) => ({ name: a.name, block: false, description: a.description, deprecated: a.deprecated })),
    ...blocks.map((b) => ({ name: b.name, block: true, description: b.block?.description, deprecated: b.block?.deprecated })),
  ]
    .filter((o) => o.name.includes(q))
    .sort((a, b) => rank(a.name) - rank(b.name) || Number(a.deprecated ?? 0) - Number(b.deprecated ?? 0));
  const pick = (o: { name: string; block: boolean }) => {
    (o.block ? onBlock : onAttribute)(o.name);
    setQuery(null);
  };
  const free = !strict && /^[a-z_][\w-]*$/i.test(query.trim());
  return (
    <div className="add-panel">
      <input
        autoFocus
        aria-label="Search arguments"
        placeholder={strict ? "Search arguments" : "Argument name"}
        value={query}
        spellCheck={false}
        onChange={(e) => setQuery(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape") setQuery(null);
          if (e.key === "Enter" && options[0]) pick(options[0]);
          else if (e.key === "Enter" && free) pick({ name: query.trim(), block: false });
        }}
      />
      <button className="icon" aria-label="Close" onClick={() => setQuery(null)}>
        ×
      </button>
      <ul>
        {options.slice(0, 60).map((o) => (
          <li key={`${o.block}${o.name}`}>
            <button onClick={() => pick(o)}>
              <span className="mono">{o.name}</span>
              {o.block && <span className="tag">block</span>}
              {o.deprecated && <span className="tag">deprecated</span>}
              {o.description && <small>{o.description.split("\n")[0]}</small>}
            </button>
          </li>
        ))}
        {free && (
          <>
            <li><button onClick={() => pick({ name: query.trim(), block: false })}>Add argument <span className="mono">{query.trim()}</span></button></li>
            {!noBlocks && <li><button onClick={() => pick({ name: query.trim(), block: true })}>Add block <span className="mono">{query.trim()}</span></button></li>}
          </>
        )}
        {strict && options.length === 0 && <li className="hint">Nothing matches.</li>}
      </ul>
    </div>
  );
}
