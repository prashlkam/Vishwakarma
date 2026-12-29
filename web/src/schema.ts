import { useEffect, useState } from "react";
import { api, ApiError } from "./api";
import { isLocalModule, providerName, providerRef, type ProviderRef } from "./doc";
import { useStore } from "./store";
import type { Node, SchemaResponse } from "./types.gen";

export type SchemaState =
  | { state: "loading" }
  | { state: "ready"; schema: SchemaResponse }
  /** Fetchable if downloading it would help. */
  | { state: "missing"; error: string; fetchable: boolean }
  | { state: "none" };

const cache = new Map<string, Promise<SchemaState>>();

function lookup(epoch: number, ref: ProviderRef, kind: string, type: string): Promise<SchemaState> {
  const key = [epoch, ref.source, ref.version, kind, type].join("|");
  // The files of a local module can be edited at any time.
  const keep = kind !== "module" || !isLocalModule(ref.source);
  let found = keep ? cache.get(key) : undefined;
  if (!found) {
    found = (kind === "module" ? api.module(ref.source, ref.version) : api.schema(ref, kind, type)).then(
      (schema): SchemaState => ({ state: "ready", schema }),
      (e: unknown): SchemaState => {
        if (!(e instanceof ApiError) || e.status === 0) cache.delete(key);
        // An unknown type is not found either, but then the provider is here.
        const fetchable = e instanceof ApiError && e.status === 404 && !e.message.includes(" has no ");
        return { state: "missing", error: e instanceof Error ? e.message : String(e), fetchable };
      },
    );
    if (keep) cache.set(key, found);
  }
  return found;
}

function useLookup(ref: ProviderRef | null, kind: string, type: string): SchemaState {
  const epoch = useStore((s) => s.schemaEpoch);
  const [result, setResult] = useState<SchemaState>({ state: "loading" });
  const source = ref?.source;
  const version = ref?.version ?? "";
  useEffect(() => {
    if (!source) return setResult({ state: "none" });
    let current = true;
    setResult({ state: "loading" });
    void lookup(epoch, { name: "", source, version }, kind, type).then((r) => current && setResult(r));
    return () => void (current = false);
  }, [epoch, source, version, kind, type]);
  return result;
}

/** The schema describing a node: of its type or, for a module, of its source. */
export function useNodeSchema(node: Node | undefined): SchemaState {
  const project = useStore((s) => s.project);
  const name = node ? providerName(node) : "";
  const known = name !== "" && name !== "terraform";
  const module = node?.kind === "module" && node.source ? { name: "", source: node.source, version: node.version ?? "" } : null;
  return useLookup(module ?? (known ? providerRef(project, name) : null), node?.kind ?? "", node?.type ?? "");
}

export function useProviderSchema(ref: ProviderRef): SchemaState {
  return useLookup(ref, "provider", "");
}
