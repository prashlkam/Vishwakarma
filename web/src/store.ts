import { create } from "zustand";
import { api, ApiError } from "./api";
import * as doc from "./doc";
import type { ConflictResponse, Diagnostic, GenerateResponse, Note, Project, StatusResponse, ValidateResponse } from "./types.gen";

export type Dialog =
  | { kind: "connect"; a: string; b: string }
  | { kind: "export" }
  | { kind: "conflict"; revision: string }
  | { kind: "imported"; notes: Note[] };

interface TerraformRun {
  running: boolean;
  /** Null until it has run, and again once the project changed since. */
  diagnostics: Diagnostic[] | null;
  valid: boolean;
}

interface State {
  status: StatusResponse | null;
  loadError: string | null;
  project: Project;
  saved: Project;
  revision: string;
  saving: boolean;
  past: Project[];
  future: Project[];
  /** Selected node IDs. */
  selection: string[];
  /** The selected connection: every edge from one node to another. */
  pair: { source: string; target: string } | null;
  /** Asks the canvas to select and show a node; the counter makes repeats count. */
  focus: { id: string; count: number } | null;
  generated: GenerateResponse | null;
  validation: ValidateResponse | null;
  terraform: TerraformRun;
  /** Goes up whenever a whole project was loaded or imported. */
  opened: number;
  /** Goes up whenever a schema was downloaded. */
  schemaEpoch: number;
  dialog: Dialog | null;
  toast: { text: string; error: boolean; count: number } | null;

  load(): Promise<void>;
  /** Saves over the given revision of the file; by default, the one that was opened. */
  save(over?: string): Promise<void>;
  /** Applies a change. Changes with the same key in quick succession undo as one. */
  change(next: Project | ((p: Project) => Project), key?: string): void;
  undo(): void;
  redo(): void;
  select(nodes: string[], pair?: State["pair"]): void;
  show(id: string): void;
  open(dialog: Dialog | null): void;
  notify(text: string, error?: boolean): void;
  runTerraform(): Promise<void>;
  importFiles(): Promise<void>;
}

const HISTORY = 200;
const COALESCE_MS = 1200;
let last = { key: "", at: 0 };

const idle: TerraformRun = { running: false, diagnostics: null, valid: false };

export function errorText(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

export const useStore = create<State>()((set, get) => {
  /** Switches to another document, dropping what only applied to the old one. */
  const replace = (project: Project): Partial<State> => {
    const ids = new Set(project.nodes?.map((n) => n.id));
    const { selection, pair, terraform, project: before } = get();
    return {
      project,
      selection: selection.every((id) => ids.has(id)) ? selection : selection.filter((id) => ids.has(id)),
      pair: pair && project.edges?.some((e) => e.source === pair.source && e.target === pair.target) ? pair : null,
      terraform: terraform.diagnostics && !doc.sameContent(before, project) ? idle : terraform,
    };
  };

  return {
    status: null,
    loadError: null,
    project: doc.emptyProject(),
    saved: doc.emptyProject(),
    revision: "",
    saving: false,
    past: [],
    future: [],
    selection: [],
    pair: null,
    focus: null,
    generated: null,
    validation: null,
    terraform: idle,
    opened: 0,
    schemaEpoch: 0,
    dialog: null,
    toast: null,

    async load() {
      try {
        const [status, { project, revision }] = await Promise.all([api.status(), api.load()]);
        set({ ...replace(project), status, revision, saved: project, past: [], future: [], loadError: null, dialog: null, opened: get().opened + 1 });
      } catch (e) {
        // With a project already open, keep it: it may be the only good copy.
        if (get().status) get().notify(errorText(e), true);
        else set({ loadError: errorText(e) });
      }
    },

    async save(over = get().revision) {
      const { project, saving } = get();
      if (saving) return;
      set({ saving: true });
      try {
        const result = await api.save(project, over);
        set({ revision: result.revision, saved: project, dialog: null, status: await api.status() });
      } catch (e) {
        if (e instanceof ApiError && e.status === 409) set({ dialog: { kind: "conflict", revision: (e.body as ConflictResponse).revision } });
        else get().notify(errorText(e), true);
      } finally {
        set({ saving: false });
      }
    },

    change(next, key = "") {
      const { project, past } = get();
      const updated = typeof next === "function" ? next(project) : next;
      if (updated === project) return;
      const now = Date.now();
      const joined = key !== "" && key === last.key && now - last.at < COALESCE_MS && past.length > 0;
      last = { key, at: now };
      set({ ...replace(updated), past: joined ? past : [...past.slice(-HISTORY + 1), project], future: [] });
    },

    undo() {
      const { past, future, project } = get();
      const previous = past[past.length - 1];
      if (!previous) return;
      last = { key: "", at: 0 };
      set({ ...replace(previous), past: past.slice(0, -1), future: [project, ...future] });
    },

    redo() {
      const { past, future, project } = get();
      const next = future[0];
      if (!next) return;
      last = { key: "", at: 0 };
      set({ ...replace(next), past: [...past, project], future: future.slice(1) });
    },

    select(selection, pair = null) {
      const now = get();
      const same = selection.length === now.selection.length && selection.every((id, i) => id === now.selection[i]);
      if (same && pair?.source === now.pair?.source && pair?.target === now.pair?.target) return;
      set({ selection, pair });
    },
    show: (id) => set({ focus: { id, count: (get().focus?.count ?? 0) + 1 }, selection: [id], pair: null }),
    open: (dialog) => set({ dialog }),
    notify: (text, error = false) => set({ toast: { text, error, count: (get().toast?.count ?? 0) + 1 } }),

    async runTerraform() {
      const { project } = get();
      set({ terraform: { ...idle, running: true } });
      try {
        const result = await api.validate(project, true);
        // Only keep the answer if it is still about what is on screen.
        if (!doc.sameContent(project, get().project)) {
          set({ terraform: idle });
          get().notify("The project changed while Terraform was running. Run it again.");
          return;
        }
        set({ terraform: { running: false, diagnostics: result.diagnostics, valid: result.valid } });
        if (result.diagnostics.length === 0) get().notify("Terraform found no problems.");
      } catch (e) {
        set({ terraform: idle });
        get().notify(errorText(e), true);
      }
    },

    async importFiles() {
      try {
        const { project, notes } = await api.import();
        get().change(project);
        set({ dialog: { kind: "imported", notes }, opened: get().opened + 1 });
      } catch (e) {
        get().notify(errorText(e), true);
      }
    },
  };
});

let known: { from: unknown[]; list: Diagnostic[] } = { from: [], list: [] };

/** Every known problem. The list stays the same object until one of them changes. */
export function allProblems(s: Pick<State, "generated" | "validation" | "terraform">): Diagnostic[] {
  const from = [s.validation, s.terraform.diagnostics, s.generated];
  if (from.some((x, i) => x !== known.from[i]) || known.from.length === 0) {
    const warnings = (s.generated?.warnings ?? []).map((w): Diagnostic => ({ ...w, severity: "warning" }));
    known = { from, list: [...(s.validation?.diagnostics ?? []), ...(s.terraform.diagnostics ?? []), ...warnings] };
  }
  return known.list;
}
