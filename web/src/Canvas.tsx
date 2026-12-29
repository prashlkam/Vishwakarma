import {
  Background, type Connection, ConnectionMode, Controls, type Edge as FlowEdge, Handle, MarkerType, MiniMap,
  type Node as FlowNode, NodeChangeset, type NodeProps, Position, ReactFlow, useReactFlow, ViewportPortal,
} from "@xyflow/react";
import { memo, useEffect, useMemo, useRef, useState } from "react";
import { useShallow } from "zustand/react/shallow";
import * as doc from "./doc";
import { DRAG_TYPE } from "./Palette";
import { allProblems, useStore } from "./store";
import type { Node, Project } from "./types.gen";

type CardNode = FlowNode<{ node: Node }, "card">;

const NodeCard = memo(function NodeCard({ data: { node }, selected }: NodeProps<CardNode>) {
  const problems = useStore(useShallow((s) => allProblems(s).filter((d) => d.nodeId === node.id)));
  const errors = problems.filter((d) => d.severity === "error").length;
  const repeat = node.meta?.forEach ? "for_each" : node.meta?.count ? "count" : null;
  return (
    <div className={`card ${node.kind} ${selected ? "selected" : ""} ${errors ? "bad" : ""}`}>
      <Handle type="target" position={Position.Left} aria-label="Connect" />
      <div className="card-type">
        {node.kind === "data" && "data · "}
        {node.kind === "module" ? `module · ${node.source ?? ""}${node.version ? ` ${node.version}` : ""}` : node.type}
      </div>
      <div className="card-name">
        {node.name}
        {node.mode === "raw" && <span className="tag">HCL</span>}
        {repeat && <span className="tag">{repeat}</span>}
      </div>
      {problems.length > 0 && (
        <span className={errors ? "badge" : "badge warning"} title={problems.map((d) => d.message).join("\n")}>
          {errors || problems.length}
        </span>
      )}
      <Handle type="source" position={Position.Right} aria-label="Connect" />
    </div>
  );
});

const nodeTypes = { card: NodeCard };

// Lines run from what is used to what uses it, the way data flows.
const lineId = (source: string, target: string) => `${target}>${source}`;

function toLines(p: Project, references: { source: string; target: string }[], pair: { source: string; target: string } | null, bad: Set<string>): FlowEdge[] {
  const lines = new Map<string, FlowEdge>();
  for (const e of p.edges ?? []) {
    const id = lineId(e.source, e.target);
    const label = e.kind === "depends_on" ? "depends_on" : (e.sourceAttr ?? "");
    const line = lines.get(id);
    const names = [...((line?.data?.names as string[] | undefined) ?? []), label];
    const only = names.every((n) => n === "depends_on");
    lines.set(id, {
      id,
      source: e.target,
      target: e.source,
      selected: pair?.source === e.source && pair.target === e.target,
      data: { names },
      label: names.length > 2 ? `${names[0]} +${names.length - 1}` : names.join(", "),
      markerEnd: { type: MarkerType.ArrowClosed },
      className: `${only ? "order" : ""} ${bad.has(e.id) || line?.className?.includes("bad") ? "bad" : ""}`,
    });
  }
  for (const r of references) {
    const id = lineId(r.source, r.target);
    if (lines.has(id)) continue;
    lines.set(id, {
      id, source: r.target, target: r.source, className: "implied", selectable: false, deletable: false, focusable: false,
      markerEnd: { type: MarkerType.ArrowClosed },
    });
  }
  return [...lines.values()];
}

export function Canvas() {
  const project = useStore((s) => s.project);
  const references = useStore((s) => s.generated?.references);
  const pair = useStore((s) => s.pair);
  const focus = useStore((s) => s.focus);
  const problems = useStore(useShallow(allProblems));
  const flow = useReactFlow<CardNode>();
  // React Flow adds sizes and drag state to nodes, so it gets its own copy.
  const [nodes, setNodes] = useState<CardNode[]>([]);

  useEffect(() => {
    setNodes((old) => {
      const before = new Map(old.map((n) => [n.id, n]));
      const chosen = new Set(useStore.getState().selection);
      return (project.nodes ?? []).map((node): CardNode => {
        const known = before.get(node.id);
        if (known && known.data.node === node) return known;
        return {
          ...known, id: node.id, type: "card", data: { node }, position: node.position, ariaLabel: doc.address(node),
          selected: known?.selected ?? chosen.has(node.id),
        };
      });
    });
  }, [project.nodes]);

  const lines = useMemo(() => {
    const bad = new Set(problems.flatMap((d) => (d.edgeId ? [d.edgeId] : [])));
    const here = new Set(project.nodes?.map((n) => n.id));
    return toLines(project, (references ?? []).filter((r) => here.has(r.source) && here.has(r.target)), pair, bad);
  }, [project, references, pair, problems]);

  // Bring a node into view when something else asks for it.
  const shown = useRef(0);
  useEffect(() => {
    if (!focus || focus.count === shown.current || !nodes.some((n) => n.id === focus.id && n.measured?.width)) return;
    shown.current = focus.count;
    setNodes((all) => all.map((n) => (n.selected === (n.id === focus.id) ? n : { ...n, selected: n.id === focus.id })));
    const box = document.querySelector(".canvas")!.getBoundingClientRect();
    const node = nodes.find((n) => n.id === focus.id)!;
    const at = flow.flowToScreenPosition(node.position);
    const visible = at.x > box.left + 20 && at.y > box.top + 20 && at.x < box.right - 240 && at.y < box.bottom - 80;
    if (!visible) void flow.setCenter(node.position.x + 110, node.position.y + 30, { zoom: Math.max(flow.getZoom(), 0.8), duration: 250 });
  }, [focus, nodes, flow]);

  // Show everything once a project was opened or imported, but leave the view
  // alone when the first node is added: it should stay where it was dropped.
  const opened = useStore((s) => s.opened);
  const fitted = useRef(0);
  const inProject = project.nodes ?? [];
  const ready = nodes.length === inProject.length && nodes.every((n, i) => n.data.node === inProject[i] && n.measured?.width);
  useEffect(() => {
    if (!ready || fitted.current === opened) return;
    fitted.current = opened;
    if (nodes.length > 0) void flow.fitView({ padding: "60px", maxZoom: 1 });
  }, [ready, opened, nodes, flow]);

  const connect = (c: Connection) => {
    if (c.source !== c.target) useStore.getState().open({ kind: "connect", a: c.source, b: c.target });
  };

  return (
    <div
      className="canvas"
      onDragOver={(e) => {
        if (!e.dataTransfer.types.includes(DRAG_TYPE)) return;
        e.preventDefault();
        e.dataTransfer.dropEffect = "copy";
      }}
      onDrop={(e) => {
        const data = e.dataTransfer.getData(DRAG_TYPE);
        if (!data) return;
        e.preventDefault();
        const at = flow.screenToFlowPosition({ x: e.clientX - 20, y: e.clientY - 20 });
        const { project: now, change, show } = useStore.getState();
        const [next, id] = doc.addNode(now, JSON.parse(data) as doc.NewNode, at);
        change(next);
        show(id);
      }}
    >
      <ReactFlow
        nodes={nodes}
        edges={lines}
        nodeTypes={nodeTypes}
        connectionMode={ConnectionMode.Loose}
        minZoom={0.1}
        snapToGrid
        snapGrid={[10, 10]}
        deleteKeyCode={["Delete", "Backspace"]}
        onNodesChange={(changes) => {
          // Deleting goes through the document instead; see onDelete.
          const kept = new NodeChangeset<CardNode>([...changes].filter((c) => c.type !== "remove"));
          setNodes((all) => kept.applyTo(all));
        }}
        onSelectionChange={({ nodes: picked, edges }) => {
          const line = picked.length === 0 && edges.length === 1 ? edges[0] : undefined;
          const { select, pair: now } = useStore.getState();
          // Lines are redrawn from the document, which briefly deselects them.
          if (picked.length === 0 && !line && now) return;
          select(picked.map((n) => n.id), line ? { source: line.target, target: line.source } : null);
        }}
        onEdgeClick={(_, line) => line.selectable !== false && useStore.getState().select([], { source: line.target, target: line.source })}
        onPaneClick={() => useStore.getState().select([])}
        onNodeDragStop={(_, __, moved) => useStore.getState().change((p) => doc.moveNodes(p, new Map(moved.map((n) => [n.id, n.position]))))}
        onDelete={({ nodes: gone, edges }) => {
          const pairs = new Set(edges.map((e) => e.id));
          const { project: now, change, notify } = useStore.getState();
          const ids = (now.edges ?? []).filter((e) => pairs.has(lineId(e.source, e.target))).map((e) => e.id);
          const next = doc.removeNodes(doc.removeEdges(now, ids), gone.map((n) => n.id));
          change(next);
          const missed = gone.map((n) => doc.address(n.data.node)).filter((a) => doc.isMentioned(next, a));
          if (missed.length) notify(`Something still refers to ${missed.join(", ")}.`, true);
        }}
        onConnect={connect}
      >
        <Hulls nodes={nodes} />
        <Background gap={20} />
        <Controls showInteractive={false} />
        {nodes.length > 8 && <MiniMap pannable zoomable nodeClassName={(n) => (n as CardNode).data.node.kind} />}
      </ReactFlow>
      {nodes.length === 0 && <Empty />}
    </div>
  );
}

/** Outlines the nodes that share a file. */
function Hulls({ nodes }: { nodes: CardNode[] }) {
  const groups = useStore((s) => s.project.groups) ?? [];
  return (
    <ViewportPortal>
      {groups.map((g, i) => {
        const members = nodes.filter((n) => n.data.node.groupId === g.id && n.measured?.width);
        if (members.length === 0) return null;
        const left = Math.min(...members.map((n) => n.position.x)) - 20;
        const top = Math.min(...members.map((n) => n.position.y)) - 36;
        const right = Math.max(...members.map((n) => n.position.x + (n.measured?.width ?? 0))) + 20;
        const bottom = Math.max(...members.map((n) => n.position.y + (n.measured?.height ?? 0))) + 20;
        return (
          <div key={g.id} className={`hull hue-${i % 6}`} style={{ transform: `translate(${left}px, ${top}px)`, width: right - left, height: bottom - top }}>
            <span>{doc.groupFile(g)}</span>
          </div>
        );
      })}
    </ViewportPortal>
  );
}

function Empty() {
  const status = useStore((s) => s.status);
  const { importFiles } = useStore.getState();
  return (
    <div className="empty">
      <h2>Nothing here yet</h2>
      <p>Pick a resource on the left to add it, or drag it here. Then draw a line between two nodes to connect them.</p>
      {status?.canImport && (
        <p>
          There are .tf files in this folder. <button className="primary" onClick={() => void importFiles()}>Import them</button>
        </p>
      )}
    </div>
  );
}
