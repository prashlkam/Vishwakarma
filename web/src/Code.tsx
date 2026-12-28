import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { bracketMatching, HighlightStyle, indentUnit, StreamLanguage, type StreamParser, syntaxHighlighting } from "@codemirror/language";
import { type Diagnostic, linter, lintGutter } from "@codemirror/lint";
import { Compartment, EditorState, type Extension } from "@codemirror/state";
import { Decoration, EditorView, keymap, lineNumbers } from "@codemirror/view";
import { tags } from "@lezer/highlight";
import { useEffect, useRef } from "react";
import { api } from "./api";

interface HclState {
  heredoc: string | null;
  comment: boolean;
}

const hcl: StreamParser<HclState> = {
  name: "hcl",
  startState: () => ({ heredoc: null, comment: false }),
  token(stream, state) {
    if (state.comment) {
      if (stream.skipTo("*/")) {
        stream.match("*/");
        state.comment = false;
      } else stream.skipToEnd();
      return "comment";
    }
    if (state.heredoc) {
      if (stream.string.trim() === state.heredoc) state.heredoc = null;
      stream.skipToEnd();
      return "string";
    }
    if (stream.eatSpace()) return null;
    if (stream.match(/^(#|\/\/).*/)) return "comment";
    if (stream.match("/*")) {
      state.comment = true;
      return "comment";
    }
    const heredoc = stream.match(/^<<-?([A-Za-z_][\w-]*)/) as RegExpMatchArray | null;
    if (heredoc) {
      state.heredoc = heredoc[1]!;
      return "string";
    }
    if (stream.match(/^"(?:[^"\\$]|\\.|\$(?!\{)|\$\{[^}]*\})*"?/)) return "string";
    if (stream.match(/^\d+(\.\d+)?/)) return "number";
    if (stream.match(/^(true|false|null)\b/)) return "atom";
    if (stream.match(/^[A-Za-z_][\w-]*(?=\s*=(?!=))/)) return "propertyName";
    if (stream.match(/^[A-Za-z_][\w-]*(?=(\s+"[^"]*")*\s*\{)/)) return "keyword";
    if (stream.match(/^[A-Za-z_][\w-]*/)) return "variableName";
    stream.next();
    return null;
  },
};

const colors = HighlightStyle.define([
  { tag: tags.comment, color: "var(--code-comment)", fontStyle: "italic" },
  { tag: tags.string, color: "var(--code-string)" },
  { tag: [tags.number, tags.atom], color: "var(--code-number)" },
  { tag: tags.keyword, color: "var(--code-keyword)", fontWeight: "600" },
  { tag: tags.propertyName, color: "var(--code-property)" },
]);

const base: Extension = [
  lineNumbers(),
  StreamLanguage.define(hcl),
  syntaxHighlighting(colors),
  indentUnit.of("  "),
  EditorView.theme({ "&": { height: "100%" }, ".cm-scroller": { fontFamily: "var(--mono)", lineHeight: "1.55" } }),
];

/** Checks syntax with the same parser that generates the files. */
const syntaxCheck = linter(
  async (view): Promise<Diagnostic[]> => {
    const { errors } = await api.checkRaw(view.state.doc.toString()).catch(() => ({ errors: [] }));
    const { doc } = view.state;
    return errors.map((e) => {
      const line = doc.line(Math.min(Math.max(e.line, 1), doc.lines));
      const from = Math.min(line.from + Math.max(e.column - 1, 0), line.to);
      return { from, to: Math.max(from, line.to), severity: "error", message: e.message };
    });
  },
  { delay: 350 },
);

export interface LineRange {
  startLine: number;
  endLine: number;
}

interface Props {
  value: string;
  label: string;
  /** Leave out to make it read-only. */
  onChange?: (value: string) => void;
  /** Lines to mark; the first is scrolled into view when they change. */
  highlight?: LineRange[];
}

export function Code({ value, label, onChange, highlight }: Props) {
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const marks = useRef(new Compartment());
  const change = useRef(onChange);
  change.current = onChange;
  const editable = onChange !== undefined;
  const initial = useRef(value);
  initial.current = value;

  useEffect(() => {
    const extensions: Extension[] = [base, marks.current.of([]), EditorView.contentAttributes.of({ "aria-label": label })];
    if (editable) {
      extensions.push(
        history(), bracketMatching(), lintGutter(), syntaxCheck,
        keymap.of([...defaultKeymap, ...historyKeymap, indentWithTab]),
        EditorView.updateListener.of((u) => u.docChanged && change.current?.(u.state.doc.toString())),
      );
    } else {
      extensions.push(EditorState.readOnly.of(true));
    }
    const v = new EditorView({ parent: host.current!, state: EditorState.create({ doc: initial.current, extensions }) });
    view.current = v;
    return () => v.destroy();
  }, [editable, label]);

  useEffect(() => {
    const v = view.current;
    if (v && v.state.doc.toString() !== value)
      v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: value } });
  }, [value]);

  const key = JSON.stringify(highlight ?? []);
  useEffect(() => {
    const v = view.current;
    if (!v) return;
    const ranges = (JSON.parse(key) as LineRange[]).filter((r) => r.endLine <= v.state.doc.lines);
    const lines = new Set<number>();
    for (const r of ranges) for (let n = r.startLine; n <= r.endLine; n++) lines.add(n);
    const decorations = Decoration.set(
      [...lines].sort((a, b) => a - b).map((n) => Decoration.line({ class: "cm-marked" }).range(v.state.doc.line(n).from)),
    );
    const effects = [marks.current.reconfigure(EditorView.decorations.of(decorations))];
    if (ranges[0]) effects.push(EditorView.scrollIntoView(v.state.doc.line(ranges[0].startLine).from, { y: "start", yMargin: 24 }));
    v.dispatch({ effects });
  }, [key, value]);

  return <div className={editable ? "code editable" : "code"} ref={host} />;
}
