import { ReactFlowProvider, useReactFlow } from "@xyflow/react";
import { useEffect, useMemo, useState } from "react";
import { api } from "./api";
import { BottomPanel } from "./BottomPanel";
import { Canvas } from "./Canvas";
import { Dialogs } from "./dialogs";
import * as doc from "./doc";
import { Inspector } from "./Inspector";
import { Palette } from "./Palette";
import { ProjectPanel } from "./ProjectPanel";
import { errorText, useStore } from "./store";

export function App() {
  const loaded = useStore((s) => s.status !== null);
  const error = useStore((s) => s.loadError);
  useEffect(() => void useStore.getState().load(), []);
  useChecks();
  useShortcuts();
  if (error)
    return (
      <div className="empty">
        <h2>The project could not be opened</h2>
        <pre className="error-text">{error}</pre>
        <button onClick={() => void useStore.getState().load()}>Try again</button>
      </div>
    );
  if (!loaded) return null;
  return (
    <ReactFlowProvider>
      <div className="app">
        <TopBar />
        <Sidebar />
        <main>
          <Canvas />
          <BottomPanel />
        </main>
        <Inspector />
      </div>
      <Dialogs />
      <Toast />
      <Suggestions />
    </ReactFlowProvider>
  );
}

/** Regenerates and checks the project shortly after each change. */
function useChecks() {
  const project = useStore((s) => s.project);
  const epoch = useStore((s) => s.schemaEpoch);
  const loaded = useStore((s) => s.status !== null);
  useEffect(() => {
    if (!loaded) return;
    const controller = new AbortController();
    const timer = setTimeout(() => {
      Promise.all([api.generate(project, controller.signal), api.validate(project, false, controller.signal)]).then(
        ([generated, validation]) => useStore.setState({ generated, validation }),
        (e: unknown) => controller.signal.aborted || useStore.getState().notify(errorText(e), true),
      );
    }, 200);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [project, epoch, loaded]);
}

function useShortcuts() {
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!(e.ctrlKey || e.metaKey)) return;
      const s = useStore.getState();
      const key = e.key.toLowerCase();
      if (key === "s") {
        e.preventDefault();
        void s.save();
        return;
      }
      // Text fields and the editor have their own undo.
      const target = e.target as HTMLElement;
      if (target.closest("input, textarea, [contenteditable=true], dialog")) return;
      if (key === "z" || key === "y") {
        e.preventDefault();
        if (key === "y" || e.shiftKey) s.redo();
        else s.undo();
      } else if (key === "d" && s.selection.length) {
        e.preventDefault();
        s.change(doc.duplicateNodes(s.project, s.selection)[0]);
      }
    };
    const onLeave = (e: BeforeUnloadEvent) => {
      const s = useStore.getState();
      if (s.project !== s.saved) e.preventDefault();
    };
    window.addEventListener("keydown", onKey);
    window.addEventListener("beforeunload", onLeave);
    return () => {
      window.removeEventListener("keydown", onKey);
      window.removeEventListener("beforeunload", onLeave);
    };
  }, []);
}

function TopBar() {
  const status = useStore((s) => s.status)!;
  const dirty = useStore((s) => s.project !== s.saved);
  const saving = useStore((s) => s.saving);
  const canUndo = useStore((s) => s.past.length > 0);
  const canRedo = useStore((s) => s.future.length > 0);
  const terraform = useStore((s) => s.terraform);
  const flow = useReactFlow();
  const { save, undo, redo, open, runTerraform, importFiles } = useStore.getState();
  return (
    <header className="topbar">
      <img src="/icon.svg" alt="" width="22" height="22" />
      <span className="path" title={status.projectPath}>
        <span className="mono">{status.projectPath.split(/[\\/]/).pop()}</span>
        {dirty && <span className="hint">unsaved</span>}
      </span>
      <span className="group">
        <button onClick={undo} disabled={!canUndo} title="Ctrl+Z">Undo</button>
        <button onClick={redo} disabled={!canRedo} title="Ctrl+Shift+Z">Redo</button>
        <button
          title="Arrange the canvas from left to right"
          onClick={() => {
            useStore.getState().change((p) => doc.tidy(p, useStore.getState().generated?.references ?? []));
            setTimeout(() => void flow.fitView({ padding: "60px", maxZoom: 1, duration: 250 }), 50);
          }}
        >
          Tidy
        </button>
      </span>
      <span className="space" />
      <button onClick={() => void importFiles()} title={`Read the .tf files in ${status.dir}`}>Import</button>
      <button
        onClick={() => void runTerraform()}
        disabled={terraform.running || !status.terraform}
        title={status.terraform ? "Runs terraform validate" : "Terraform is not installed"}
      >
        {terraform.running ? "Checking…" : terraform.diagnostics && terraform.valid ? "Checked with Terraform ✓" : "Check with Terraform"}
      </button>
      <button onClick={() => open({ kind: "export" })}>Export</button>
      <button className="primary" onClick={() => void save()} disabled={!dirty || saving} title="Ctrl+S">Save</button>
    </header>
  );
}

function Sidebar() {
  const [tab, setTab] = useState<"add" | "project">("add");
  return (
    <nav className="sidebar" aria-label="Project contents">
      <div className="tabs" role="tablist" aria-label="Sidebar">
        <button role="tab" aria-selected={tab === "add"} onClick={() => setTab("add")}>Add</button>
        <button role="tab" aria-selected={tab === "project"} onClick={() => setTab("project")}>Project</button>
      </div>
      <div className="scroll">{tab === "add" ? <Palette /> : <ProjectPanel />}</div>
    </nav>
  );
}

function Toast() {
  const toast = useStore((s) => s.toast);
  const [hidden, setHidden] = useState(0);
  useEffect(() => {
    if (!toast) return;
    const timer = setTimeout(() => setHidden(toast.count), toast.error ? 9000 : 4500);
    return () => clearTimeout(timer);
  }, [toast]);
  const visible = toast && toast.count !== hidden;
  return (
    <div role="status" className="toasts">
      {visible && (
        <div className={toast.error ? "toast error" : "toast"}>
          {toast.text}
          <button className="icon" aria-label="Dismiss" onClick={() => setHidden(toast.count)}>×</button>
        </div>
      )}
    </div>
  );
}

/** What reference and type fields complete to. */
function Suggestions() {
  const project = useStore((s) => s.project);
  const references = useMemo(
    () => [
      ...(project.nodes ?? []).filter((n) => !doc.repeats(n) && n.kind !== "module").map((n) => `${doc.address(n)}.id`),
      ...(project.locals ?? []).map((l) => `local.${l.name}`),
      ...(project.variables ?? []).map((v) => `var.${v.name}`),
    ],
    [project],
  );
  return (
    <>
      <datalist id="references">{references.map((r) => <option key={r} value={r} />)}</datalist>
      <datalist id="types">{["string", "number", "bool", "list(string)", "map(string)", "set(string)", "any"].map((t) => <option key={t} value={t} />)}</datalist>
    </>
  );
}
