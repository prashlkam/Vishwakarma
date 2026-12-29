// Operations on the project document. Everything here is a pure function from
// one document to the next, which is what makes undo simple.
import { mentions, replaceReference } from "./hcl";
import {
  type Block,
  DOCUMENT_VERSION,
  type Edge,
  type MetaArgs,
  type Node,
  type NodeKind,
  type Position,
  type Project,
  type ProviderConfig,
  type Value,
} from "./types.gen";

export const NAME = /^[A-Za-z_][A-Za-z0-9_-]*$/;

export function emptyProject(): Project {
  return { version: DOCUMENT_VERSION, terraform: {} };
}

export function address(n: Node): string {
  switch (n.kind) {
    case "data":
      return `data.${n.type}.${n.name}`;
    case "module":
      return `module.${n.name}`;
    default:
      return `${n.type}.${n.name}`;
  }
}

export function nodeById(p: Project, id: string): Node | undefined {
  return p.nodes?.find((n) => n.id === id);
}

/** An ID nothing in the project uses yet. */
export function newId(p: Project, prefix: string): string {
  const used = new Set<string>();
  for (const list of [p.nodes, p.edges, p.groups, p.extras]) for (const x of list ?? []) used.add(x.id);
  for (let i = 1; ; i++) if (!used.has(`${prefix}${i}`)) return `${prefix}${i}`;
}

/** base, or base_2, base_3... whichever is free. */
export function uniqueName(base: string, taken: (name: string) => boolean): string {
  if (!taken(base)) return base;
  for (let i = 2; ; i++) if (!taken(`${base}_${i}`)) return `${base}_${i}`;
}

function addressTaken(p: Project, like: Node, exceptId?: string) {
  return (name: string) => (p.nodes ?? []).some((n) => n.id !== exceptId && address(n) === address({ ...like, name }));
}

export interface NewNode {
  kind: NodeKind;
  type: string;
  source?: string;
  name?: string;
  /** Local name of the provider the type was picked from. */
  provider?: string;
}

export function addNode(p: Project, spec: NewNode, position: Position): [Project, string] {
  const node: Node = {
    id: newId(p, "n"),
    kind: spec.kind,
    type: spec.type,
    name: spec.name ?? "main",
    mode: "form",
    position: { x: Math.round(position.x), y: Math.round(position.y) },
  };
  if (spec.source !== undefined) node.source = spec.source;
  // Terraform goes by the type, so google_x from google-beta has to say so.
  if (spec.provider && spec.provider !== providerName(node)) node.meta = { provider: spec.provider };
  node.name = uniqueName(node.name, addressTaken(p, node));
  return [{ ...p, nodes: [...(p.nodes ?? []), node] }, node.id];
}

export function updateNode(p: Project, id: string, change: Partial<Node>): Project {
  return { ...p, nodes: p.nodes?.map((n) => (n.id === id ? { ...n, ...change } : n)) };
}

export function updateMeta(p: Project, id: string, change: Partial<MetaArgs>): Project {
  const n = nodeById(p, id);
  return n ? updateNode(p, id, { meta: compact({ ...n.meta, ...change }) }) : p;
}

/** Drops undefined entries, so that they do not make a document look changed. */
export function compact<T extends object>(o: T): T {
  return Object.fromEntries(Object.entries(o).filter(([, v]) => v !== undefined)) as T;
}

export function moveNodes(p: Project, positions: Map<string, Position>): Project {
  return {
    ...p,
    nodes: p.nodes?.map((n) => {
      const to = positions.get(n.id);
      return to ? { ...n, position: { x: Math.round(to.x), y: Math.round(to.y) } } : n;
    }),
  };
}

export function removeNodes(p: Project, ids: Iterable<string>): Project {
  const gone = new Set(ids);
  return {
    ...p,
    nodes: p.nodes
      ?.filter((n) => !gone.has(n.id))
      .map((n) =>
        n.meta?.dependsOn?.some((d) => gone.has(d))
          ? { ...n, meta: { ...n.meta, dependsOn: n.meta.dependsOn.filter((d) => !gone.has(d)) } }
          : n,
      ),
    edges: p.edges?.filter((e) => !gone.has(e.source) && !gone.has(e.target)),
    outputs: p.outputs?.map((o) =>
      o.dependsOn?.some((d) => gone.has(d)) ? { ...o, dependsOn: o.dependsOn.filter((d) => !gone.has(d)) } : o,
    ),
  };
}

export function duplicateNodes(p: Project, ids: string[]): [Project, string[]] {
  let next = p;
  const copies = new Map<string, string>();
  for (const id of ids) {
    const original = nodeById(p, id);
    if (!original) continue;
    const copy: Node = {
      ...structuredClone(original),
      id: newId(next, "n"),
      position: { x: original.position.x + 40, y: original.position.y + 60 },
    };
    copy.name = uniqueName(original.name, addressTaken(next, copy));
    copies.set(id, copy.id);
    next = { ...next, nodes: [...(next.nodes ?? []), copy] };
  }
  // A copy refers to what the original did, or to its copy if that was included.
  for (const e of p.edges ?? []) {
    const source = copies.get(e.source);
    if (!source) continue;
    next = {
      ...next,
      edges: [...(next.edges ?? []), { ...e, id: newId(next, "e"), source, target: copies.get(e.target) ?? e.target }],
    };
  }
  return [next, [...copies.values()]];
}

// --- Values -----------------------------------------------------------------

export const literal = (value: unknown): Value => ({ kind: "literal", value });
export const expression = (expr: string): Value => ({ kind: "expression", expr });

/** Reads "aws_vpc.main.id" as a reference, and anything richer as HCL. */
export function parseReference(text: string): Value {
  const t = text.trim();
  if (/^var\.[A-Za-z_][\w-]*$/.test(t)) return { kind: "variable", name: t.slice(4) };
  if (/^[A-Za-z_][\w-]*(\.[A-Za-z_][\w-]*)+$/.test(t)) return { kind: "reference", traversal: t.split(".") };
  return expression(t);
}

/** The value as it would be written in HCL, on one line where possible. */
export function valueText(v: Value | undefined): string {
  switch (v?.kind) {
    case "literal":
      return JSON.stringify(v.value);
    case "reference":
      return v.traversal.join(".");
    case "variable":
      return `var.${v.name}`;
    case "expression":
      return v.expr;
    default:
      return "";
  }
}

/** Sets or, given undefined, removes an entry. Empty maps become undefined. */
export function withEntry<T>(map: Record<string, T> | undefined, key: string, value: T | undefined) {
  const next = { ...map };
  if (value === undefined) delete next[key];
  else next[key] = value;
  return Object.keys(next).length ? next : undefined;
}

function mapBlocks(blocks: Record<string, Block[]> | undefined, f: (v: Value) => Value): typeof blocks {
  return (
    blocks &&
    Object.fromEntries(
      Object.entries(blocks).map(([type, list]) => [
        type,
        list.map((b) => compact({ ...b, attributes: mapEntries(b.attributes, f), blocks: mapBlocks(b.blocks, f) })),
      ]),
    )
  );
}

function mapEntries(map: Record<string, Value> | undefined, f: (v: Value) => Value) {
  return map && Object.fromEntries(Object.entries(map).map(([k, v]) => [k, f(v)]));
}

/** Applies f to every value and text to every piece of HCL source. */
function mapProject(p: Project, f: (v: Value) => Value, text: (hcl: string) => string): Project {
  const opt = (v: Value | undefined) => v && f(v);
  return compact({
    ...p,
    terraform: p.terraform.backend
      ? { ...p.terraform, backend: compact({ ...p.terraform.backend, config: mapEntries(p.terraform.backend.config, f) }) }
      : p.terraform,
    providers: p.providers?.map((c) => compact({ ...c, config: mapEntries(c.config, f), blocks: mapBlocks(c.blocks, f) })),
    nodes: p.nodes?.map((n) =>
      compact({
        ...n,
        attributes: mapEntries(n.attributes, f),
        blocks: mapBlocks(n.blocks, f),
        raw: n.raw && text(n.raw),
        meta:
          n.meta &&
          compact({
            ...n.meta,
            count: opt(n.meta.count),
            forEach: opt(n.meta.forEach),
            lifecycle:
              n.meta.lifecycle &&
              compact({ ...n.meta.lifecycle, replaceTriggeredBy: n.meta.lifecycle.replaceTriggeredBy?.map(text) }),
          }),
      }),
    ),
    edges: p.edges?.map((e) => (e.targetInstance ? { ...e, targetInstance: text(e.targetInstance) } : e)),
    outputs: p.outputs?.map((o) => ({ ...o, value: f(o.value) })),
    locals: p.locals?.map((l) => ({ ...l, value: f(l.value) })),
    extras: p.extras?.map((x) => ({ ...x, hcl: text(x.hcl) })),
  });
}

/** Rewrites every reference to one name so that it points at another. */
export function rewriteReferences(p: Project, from: string, to: string): Project {
  const old = from.split(".");
  const text = (s: string) => replaceReference(s, from, to);
  return mapProject(
    p,
    (v) => {
      if (v.kind === "expression") return { ...v, expr: text(v.expr) };
      if (v.kind === "variable" && from === `var.${v.name}`) return { ...v, name: to.slice(4) };
      if (v.kind === "reference" && old.every((part, i) => v.traversal[i] === part))
        return { ...v, traversal: [...to.split("."), ...v.traversal.slice(old.length)] };
      return v;
    },
    text,
  );
}

/** Whether anything other than an edge refers to a name. */
export function isMentioned(p: Project, name: string): boolean {
  let found = false;
  const text = (s: string) => {
    found ||= mentions(s, name);
    return s;
  };
  mapProject(
    p,
    (v) => {
      if (v.kind === "expression") text(v.expr);
      else if (v.kind !== "literal" && `${valueText(v)}.`.startsWith(`${name}.`)) found = true;
      return v;
    },
    text,
  );
  return found;
}

/** Renames a node, and every reference to it. Explains why if it cannot. */
export function renameNode(p: Project, id: string, name: string): Project | string {
  const node = nodeById(p, id);
  if (!node || node.name === name) return p;
  if (!NAME.test(name)) return "Use letters, digits, _ and -, and start with a letter or _.";
  if (addressTaken(p, node, id)(name)) return `${address({ ...node, name })} already exists.`;
  return updateNode(rewriteReferences(p, address(node), address({ ...node, name })), id, { name });
}

/** Renames an entry of variables, locals or outputs, and references to it. */
export function renameEntry(p: Project, list: "variables" | "locals" | "outputs", index: number, name: string): Project | string {
  const entries = p[list] ?? [];
  const current = entries[index];
  if (!current || current.name === name) return p;
  if (!NAME.test(name)) return "Use letters, digits, _ and -, and start with a letter or _.";
  if (entries.some((e) => e.name === name)) return `${name} already exists.`;
  const prefix = { variables: "var", locals: "local", outputs: "" }[list];
  const next = prefix ? rewriteReferences(p, `${prefix}.${current.name}`, `${prefix}.${name}`) : p;
  return { ...next, [list]: next[list]!.map((e, i) => (i === index ? { ...e, name } : e)) };
}

// --- Edges ------------------------------------------------------------------

export type NewEdge = Omit<Edge, "id">;

export function addEdge(p: Project, e: NewEdge): Project {
  const same = (x: Edge) =>
    x.source === e.source &&
    x.target === e.target &&
    x.kind === e.kind &&
    x.sourceAttr === e.sourceAttr &&
    x.targetAttr === e.targetAttr &&
    x.targetInstance === e.targetInstance;
  if (p.edges?.some(same)) return p;
  const next = { ...p, edges: [...(p.edges ?? []), compact({ ...e, id: newId(p, "e") }) as Edge] };
  const source = nodeById(p, e.source);
  // An argument has one value: the connection takes over from what was typed.
  if (e.kind === "attribute" && e.sourceAttr && source?.attributes?.[e.sourceAttr])
    return updateNode(next, e.source, { attributes: withEntry(source.attributes, e.sourceAttr, undefined) });
  return next;
}

export function updateEdge(p: Project, id: string, change: Partial<Edge>): Project {
  return { ...p, edges: p.edges?.map((e) => (e.id === id ? (compact({ ...e, ...change }) as Edge) : e)) };
}

export function removeEdges(p: Project, ids: Iterable<string>): Project {
  const gone = new Set(ids);
  return { ...p, edges: p.edges?.filter((e) => !gone.has(e.id)) };
}

export function edgeText(p: Project, e: Edge): string {
  const target = nodeById(p, e.target);
  const base = target ? address(target) : e.target;
  if (e.kind === "depends_on") return base;
  const instance = e.targetInstance ? `[${e.targetInstance}]` : "";
  return `${base}${instance}.${e.targetAttr ?? ""}`;
}

/** Whether a node uses count or for_each, so that references need an index. */
export function repeats(n: Node | undefined): boolean {
  const set = (v?: Value) => v !== undefined && v.kind !== "unset";
  return set(n?.meta?.count) || set(n?.meta?.forEach);
}

// --- Providers and files ----------------------------------------------------

/** The local name of the provider a node belongs to, by terraform's rule. */
export function providerName(n: Node): string {
  if (n.kind === "module") return "";
  return (n.meta?.provider ?? n.type).split(n.meta?.provider ? "." : "_")[0]!;
}

/** The configurations a node can use besides its default one, as terraform writes them. */
export function providerChoices(p: Project, n: Node): string[] {
  const own = n.type.split("_")[0]!;
  return (p.providers ?? [])
    // Variants of a provider, such as google-beta, define the same types.
    .filter((c) => (c.name === own && c.alias) || c.name.startsWith(`${own}-`))
    .map((c) => (c.alias ? `${c.name}.${c.alias}` : c.name));
}

export function isLocalModule(source: string): boolean {
  return /^\.\.?\//.test(source);
}

/** Whether a module source is a registry address; only those have versions. */
export function isRegistryModule(source: string): boolean {
  const parts = source.split("//")[0]!.split("/");
  if (parts.length === 4) {
    const host = parts.shift()!;
    if (!/^(([\w-]+\.)+[\w-]+|localhost)(:\d+)?$/.test(host) || host === "github.com" || host === "bitbucket.org") return false;
  }
  return parts.length === 3 && parts.slice(0, 2).every((x) => /^[0-9A-Za-z]([\w-]*[0-9A-Za-z])?$/.test(x)) && /^[0-9a-z]+$/.test(parts[2]!);
}

export interface ProviderRef {
  name: string;
  source: string;
  version: string;
}

export function providerRef(p: Project, name: string): ProviderRef {
  const pin = p.providers?.find((c) => c.name === name && c.source);
  return { name, source: pin?.source ?? `hashicorp/${name}`, version: pin?.version ?? "" };
}

/** Each provider once, however many aliased configurations it has. */
export function providerNames(p: Project): string[] {
  return [...new Set((p.providers ?? []).map((c) => c.name))];
}

export function addProvider(p: Project, c: ProviderConfig): Project {
  return { ...p, providers: [...(p.providers ?? []), c] };
}

/** "6.57.1" becomes "~> 6.0": updates within the major version. */
export function constraintFor(version: string): string {
  const [major, minor] = version.split(".");
  return major === "0" ? `~> 0.${minor}.0` : `~> ${major}.0`;
}

export function groupFile(g: { name: string; file?: string }): string {
  if (g.file) return g.file;
  const stem = g.name.trim().toLowerCase().replace(/[ /.]/g, "-").replace(/[^a-z0-9_-]/g, "");
  return `${stem || "group"}.tf`;
}

export function removeGroup(p: Project, id: string): Project {
  return {
    ...p,
    groups: p.groups?.filter((g) => g.id !== id),
    nodes: p.nodes?.map((n) => (n.groupId === id ? compact({ ...n, groupId: undefined }) : n)),
  };
}

/** The same project apart from where things are on the canvas. */
export function sameContent(a: Project, b: Project): boolean {
  const strip = (p: Project) => JSON.stringify({ ...p, nodes: p.nodes?.map((n) => ({ ...n, position: 0 })) });
  return a === b || strip(a) === strip(b);
}

/** Lays nodes out in columns, with what is used left of what uses it. */
export function tidy(p: Project, references: { source: string; target: string }[]): Project {
  const uses = new Map<string, string[]>();
  for (const e of [...(p.edges ?? []), ...references]) uses.set(e.source, [...(uses.get(e.source) ?? []), e.target]);
  const columns = new Map<string, number>();
  const column = (id: string): number => {
    const known = columns.get(id);
    if (known !== undefined) return known;
    columns.set(id, 0); // stops here if there is a cycle
    const at = Math.max(-1, ...(uses.get(id) ?? []).map(column)) + 1;
    columns.set(id, at);
    return at;
  };
  // Each file gets a band of its own, so that their outlines never overlap.
  const positions = new Map<string, Position>();
  let top = 0;
  const known = new Set(p.groups?.map((g) => g.id));
  for (const band of [undefined, ...known]) {
    const rows = new Map<number, number>();
    for (const n of p.nodes ?? []) {
      if ((known.has(n.groupId ?? "") ? n.groupId : undefined) !== band) continue;
      const x = column(n.id);
      const y = rows.get(x) ?? 0;
      rows.set(x, y + 1);
      positions.set(n.id, { x: x * 320, y: top + y * 100 });
    }
    if (rows.size) top += Math.max(...rows.values()) * 100 + 60;
  }
  return moveNodes(p, positions);
}
