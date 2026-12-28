import { useEffect, useRef, useState } from "react";
import { expression, literal, parseReference, valueText } from "./doc";
import { useStore } from "./store";
import type { SchemaType, Value } from "./types.gen";

type Shape = "string" | "number" | "bool" | "list" | "map" | "any" | "complex";

/** Which literal editor suits a type. */
function shapeOf(type: SchemaType | undefined): Shape {
  if (!type || type.kind === "dynamic") return "any";
  switch (type.kind) {
    case "string":
    case "number":
    case "bool":
      return type.kind;
    case "list":
    case "set":
      return type.elementType?.kind === "string" || type.elementType?.kind === "number" ? "list" : "complex";
    case "map":
      return type.elementType?.kind === "string" ? "map" : "complex";
    default:
      return "complex";
  }
}

export function typeText(type: SchemaType | undefined): string {
  if (!type) return "";
  if (type.elementType) return `${type.kind}(${typeText(type.elementType)})`;
  return type.kind === "dynamic" ? "any" : type.kind;
}

/** Whether a literal can be shown by the editor for a shape without losing any of it. */
function fits(shape: Shape, v: unknown): boolean {
  const scalar = (x: unknown) => x !== null && typeof x !== "object";
  if (shape === "list") return Array.isArray(v) && v.every(scalar);
  if (shape === "map") return typeof v === "object" && v !== null && !Array.isArray(v) && Object.values(v).every(scalar);
  if (shape === "any") return true;
  return shape !== "complex" && scalar(v);
}

interface Props {
  value: Value | undefined;
  type?: SchemaType;
  label: string;
  /** Undefined means the argument is not set. */
  onChange: (v: Value | undefined) => void;
}

type Mode = "literal" | "variable" | "reference" | "expression";

export function ValueEditor({ value, type, label, onChange }: Props) {
  const shape = shapeOf(type);
  const set = value && value.kind !== "unset" ? value : undefined;
  // What the author picked while there is no value to tell from.
  const [picked, setPicked] = useState<Mode>(shape === "complex" ? "expression" : "literal");
  const mode: Mode = set ? (set.kind as Mode) : picked;

  const switchTo = (next: Mode) => {
    setPicked(next);
    const text = valueText(set);
    if (!set || next === mode) return;
    if (next === "expression") onChange(expression(text));
    else onChange(undefined);
  };

  return (
    <div className="value">
      <select className="value-mode" aria-label={`Kind of value for ${label}`} value={mode} onChange={(e) => switchTo(e.target.value as Mode)}>
        <option value="literal">Value</option>
        <option value="variable">Variable</option>
        <option value="reference">Reference</option>
        <option value="expression">HCL</option>
      </select>
      {mode === "literal" && <LiteralEditor shape={shape} type={type} label={label} value={set?.kind === "literal" ? set.value : undefined} onChange={onChange} />}
      {mode === "variable" && <VariablePicker label={label} value={set?.kind === "variable" ? set.name : ""} onChange={onChange} />}
      {mode === "reference" && (
        <TextInput
          label={label}
          mono
          list="references"
          placeholder="aws_vpc.main.id"
          value={valueText(set)}
          parse={(t) => (t.trim() ? [parseReference(t)] : [undefined])}
          onChange={onChange}
        />
      )}
      {mode === "expression" && (
        <textarea
          className="mono"
          aria-label={label}
          placeholder={'"${var.name}-web"'}
          rows={Math.min(12, Math.max(1, valueText(set).split("\n").length))}
          value={valueText(set)}
          onChange={(e) => onChange(e.target.value.trim() ? expression(e.target.value) : undefined)}
        />
      )}
    </div>
  );
}

function VariablePicker({ value, label, onChange }: { value: string; label: string; onChange: Props["onChange"] }) {
  const variables = useStore((s) => s.project.variables) ?? [];
  if (variables.length === 0) return <span className="hint">There are no variables yet. Add one under Project.</span>;
  return (
    <select aria-label={label} value={value} onChange={(e) => onChange(e.target.value ? { kind: "variable", name: e.target.value } : undefined)}>
      <option value="">Choose…</option>
      {value && !variables.some((v) => v.name === value) && <option value={value}>{value} (missing)</option>}
      {variables.map((v) => (
        <option key={v.name}>{v.name}</option>
      ))}
    </select>
  );
}

/** Reads what was typed where any type is allowed: 8080 and true are not strings. */
function parseAny(text: string): [Value | undefined] | string {
  const t = text.trim();
  if (t === "") return [undefined];
  if (/^(true|false|null|-?\d+(\.\d+)?)$/.test(t) || /^[[{]/.test(t)) {
    try {
      return [literal(JSON.parse(t))];
    } catch {
      return "This is not valid JSON. Pick HCL to write an expression.";
    }
  }
  return [literal(text)];
}

function parseNumber(text: string): [Value | undefined] | string {
  const t = text.trim();
  if (t === "") return [undefined];
  return Number.isFinite(Number(t)) ? [literal(Number(t))] : "Enter a number.";
}

function LiteralEditor({ shape, type, value, label, onChange }: { shape: Shape; type?: SchemaType; value: unknown; label: string; onChange: Props["onChange"] }) {
  const text = value === undefined ? "" : typeof value === "string" ? value : JSON.stringify(value);
  const effective: Shape = value !== undefined && !fits(shape, value) ? "any" : shape;
  switch (effective) {
    case "bool":
      return (
        <select aria-label={label} value={text} onChange={(e) => onChange(e.target.value ? literal(e.target.value === "true") : undefined)}>
          <option value="">Not set</option>
          <option value="true">true</option>
          <option value="false">false</option>
        </select>
      );
    case "number":
      return <TextInput label={label} value={text} parse={parseNumber} onChange={onChange} />;
    case "string":
      return <TextInput label={label} value={text} parse={(t) => [t === "" ? undefined : literal(t)]} onChange={onChange} />;
    case "list":
      return <ListEditor label={label} numbers={type?.elementType?.kind === "number"} value={(value as unknown[] | undefined) ?? []} onChange={onChange} />;
    case "map":
      return <MapEditor label={label} value={(value as Record<string, unknown> | undefined) ?? {}} onChange={onChange} />;
    default:
      return <TextInput label={label} value={text} placeholder={shape === "complex" ? "JSON" : undefined} parse={parseAny} onChange={onChange} />;
  }
}

interface TextInputProps<T> {
  value: string;
  label: string;
  placeholder?: string;
  list?: string;
  mono?: boolean;
  /** The parsed value in a tuple, or what is wrong with the text. */
  parse: (text: string) => [T] | string;
  onChange: (value: T) => void;
}

/** A text field that keeps showing what was typed even while it is not valid. */
export function TextInput<T>({ value, label, placeholder, list, mono, parse, onChange }: TextInputProps<T>) {
  const [draft, setDraft] = useState<string | null>(null);
  const error = draft === null ? null : parse(draft);
  // What was typed gives way when something else changes the value, such as undo.
  const seen = useRef(value);
  const typed = useRef(false);
  useEffect(() => {
    if (value !== seen.current && !typed.current) setDraft(null);
    seen.current = value;
    typed.current = false;
  });
  return (
    <span className="text-input">
      <input
        aria-label={label}
        aria-invalid={typeof error === "string"}
        className={mono ? "mono" : undefined}
        value={draft ?? value}
        placeholder={placeholder}
        list={list}
        spellCheck={false}
        onChange={(e) => {
          typed.current = true;
          setDraft(e.target.value);
          const parsed = parse(e.target.value);
          if (typeof parsed !== "string") onChange(parsed[0]);
        }}
        onBlur={() => typeof error !== "string" && setDraft(null)}
      />
      {typeof error === "string" && <small className="error-text">{error}</small>}
    </span>
  );
}

/** A name that takes effect when it is finished, since every reference follows. */
export function NameInput({ value, label, onRename }: { value: string; label: string; onRename: (name: string) => string | null }) {
  const [draft, setDraft] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    setDraft(null);
    setError(null);
  }, [value]);
  const finish = () => {
    const problem = draft === null || draft === value ? null : onRename(draft.trim());
    setError(problem);
    if (!problem) setDraft(null);
  };
  return (
    <span className="text-input">
      <input
        className="mono"
        aria-label={label}
        aria-invalid={error !== null}
        value={draft ?? value}
        spellCheck={false}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={finish}
        onKeyDown={(e) => {
          if (e.key === "Enter") finish();
          if (e.key === "Escape") {
            setDraft(null);
            setError(null);
          }
        }}
      />
      {error && <small className="error-text">{error}</small>}
    </span>
  );
}

/** Rows being edited, which may include ones too incomplete to be in the value. */
function useRows<R>(value: unknown, toRows: () => R[]) {
  const [rows, setRows] = useState(toRows);
  const emitted = useRef(JSON.stringify(value));
  const current = JSON.stringify(value);
  useEffect(() => {
    if (current !== emitted.current) {
      emitted.current = current;
      setRows(toRows());
    }
  });
  return { rows, setRows, emitted };
}

function ListEditor({ value, numbers, label, onChange }: { value: unknown[]; numbers: boolean; label: string; onChange: Props["onChange"] }) {
  const { rows, setRows, emitted } = useRows(value, () => (value.length ? value.map(String) : [""]));
  const update = (next: string[]) => {
    setRows(next.length ? next : [""]);
    const items = next.filter((r) => r !== "").map((r) => (numbers && Number.isFinite(Number(r)) ? Number(r) : r));
    emitted.current = JSON.stringify(items);
    onChange(items.length ? literal(items) : undefined);
  };
  return (
    <div className="rows">
      {rows.map((row, i) => (
        <div className="row" key={i}>
          <input aria-label={`${label} item ${i + 1}`} value={row} spellCheck={false} onChange={(e) => update(rows.map((r, j) => (j === i ? e.target.value : r)))} />
          <button className="icon" aria-label={`Remove item ${i + 1}`} onClick={() => update(rows.filter((_, j) => j !== i))}>×</button>
        </div>
      ))}
      <button className="link" onClick={() => setRows([...rows, ""])}>Add item</button>
    </div>
  );
}

function MapEditor({ value, label, onChange }: { value: Record<string, unknown>; label: string; onChange: Props["onChange"] }) {
  const { rows, setRows, emitted } = useRows(value, () => {
    const entries = Object.entries(value).map(([k, v]): [string, string] => [k, String(v)]);
    return entries.length ? entries : [["", ""] as [string, string]];
  });
  const update = (next: [string, string][]) => {
    setRows(next.length ? next : [["", ""]]);
    const entries = Object.fromEntries(next.filter(([k]) => k !== ""));
    emitted.current = JSON.stringify(entries);
    onChange(Object.keys(entries).length ? literal(entries) : undefined);
  };
  const edit = (i: number, k: string, v: string) => update(rows.map((r, j) => (j === i ? [k, v] : r)));
  return (
    <div className="rows">
      {rows.map(([k, v], i) => (
        <div className="row" key={i}>
          <input aria-label={`${label} key ${i + 1}`} placeholder="key" value={k} spellCheck={false} onChange={(e) => edit(i, e.target.value, v)} />
          <input aria-label={`${label} value ${i + 1}`} placeholder="value" value={v} spellCheck={false} onChange={(e) => edit(i, k, e.target.value)} />
          <button className="icon" aria-label={`Remove entry ${i + 1}`} onClick={() => update(rows.filter((_, j) => j !== i))}>×</button>
        </div>
      ))}
      <button className="link" onClick={() => setRows([...rows, ["", ""]])}>Add entry</button>
    </div>
  );
}
