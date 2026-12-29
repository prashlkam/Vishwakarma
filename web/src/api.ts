import type {
  CheckRawResponse, ErrorResponse, ExportResponse, FetchEvent, FetchRequest, GenerateResponse, ImportResponse, NodeMode, Project,
  ProjectRequest, ProjectResponse, SchemaResponse, SchemasResponse, StatusResponse, SuggestResponse, TypesResponse,
  ValidateResponse,
} from "./types.gen";
import type { ProviderRef } from "./doc";

export class ApiError extends Error {
  constructor(readonly status: number, message: string, readonly body: unknown) {
    super(message);
  }
}

async function call<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  let response: Response;
  try {
    response = await fetch(path, {
      method,
      signal,
      headers: body === undefined ? {} : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch (e) {
    if (signal?.aborted) throw e;
    throw new ApiError(0, "Cannot reach Vishwakarma. Is it still running in the terminal?", null);
  }
  const data: unknown = await response.json().catch(() => null);
  if (!response.ok) {
    const message = (data as ErrorResponse | null)?.error ?? `The request failed (${response.status}).`;
    throw new ApiError(response.status, message, data);
  }
  return data as T;
}

const post = <T>(path: string, body: ProjectRequest, signal?: AbortSignal) => call<T>("POST", path, body, signal);

const providerQuery = (ref: ProviderRef, rest: Record<string, string>) =>
  new URLSearchParams({ provider: ref.source, version: ref.version, ...rest }).toString();

export const api = {
  status: () => call<StatusResponse>("GET", "/api/status"),
  load: () => call<ProjectResponse>("GET", "/api/project"),
  save: (project: Project, revision: string) => call<ProjectResponse>("PUT", "/api/project", { project, revision }),
  generate: (project: Project, signal?: AbortSignal) => post<GenerateResponse>("/api/generate", { project }, signal),
  validate: (project: Project, terraform: boolean, signal?: AbortSignal) =>
    post<ValidateResponse>("/api/validate", { project, terraform }, signal),
  suggest: (project: Project, source: string, target: string) =>
    post<SuggestResponse>("/api/suggest", { project, source, target }),
  convert: (project: Project, node: string, mode: NodeMode) =>
    post<ProjectResponse>("/api/convert", { project, node, mode }),
  diff: (project: Project) => post<ExportResponse>("/api/diff", { project }),
  export: (project: Project, confirmed: Record<string, string>) =>
    post<ExportResponse>("/api/export", { project, confirmed }),
  import: () => call<ImportResponse>("POST", "/api/import", {}),
  checkRaw: (raw: string) => call<CheckRawResponse>("POST", "/api/check-raw", { raw }),
  types: (ref: ProviderRef, q: string, signal?: AbortSignal) =>
    call<TypesResponse>("GET", `/api/types?${providerQuery(ref, { q })}`, undefined, signal),
  schema: (ref: ProviderRef, kind: string, type: string) =>
    call<SchemaResponse>("GET", `/api/schema?${providerQuery(ref, { kind, type })}`),
  module: (source: string, version: string) =>
    call<SchemaResponse>("GET", `/api/module?${new URLSearchParams({ source, version }).toString()}`),
  schemas: () => call<SchemasResponse>("GET", "/api/schemas"),

  /** Downloads a schema, reporting progress. Resolves to the exact version, if it has one. */
  async fetchSchema(request: FetchRequest, onLog: (line: string) => void, signal: AbortSignal): Promise<string> {
    const response = await fetch("/api/schemas/fetch", {
      method: "POST",
      signal,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(request),
    });
    if (!response.ok || !response.body) {
      const data = (await response.json().catch(() => null)) as ErrorResponse | null;
      throw new ApiError(response.status, data?.error ?? "The download failed.", data);
    }
    const reader = response.body.pipeThrough(new TextDecoderStream()).getReader();
    let buffer = "";
    for (;;) {
      const { done, value } = await reader.read();
      buffer += value ?? "";
      const lines = buffer.split("\n");
      buffer = lines.pop()!;
      for (const line of lines) {
        const event = JSON.parse(line) as FetchEvent;
        if (event.error) throw new ApiError(502, event.error, event);
        if (event.done) return event.version ?? "";
        if (event.log) onLog(event.log);
      }
      if (done) throw new ApiError(0, "The download was interrupted.", null);
    }
  },
};
