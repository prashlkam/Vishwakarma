import { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { errorText, useStore } from "./store";

interface Props {
  /** As "source@version". */
  provider?: string;
  module?: { source: string; version: string };
  reason?: string;
  /** Given the exact version that was fetched. */
  onDone?: (version: string) => void;
}

/** Downloads the schema of a provider or module, with progress and a way to stop. */
export function FetchSchema({ provider, module, reason, onDone }: Props) {
  const [log, setLog] = useState<string[]>([]);
  const [error, setError] = useState<string | null>(null);
  const running = useRef<AbortController | null>(null);
  const [busy, setBusy] = useState(false);
  const terraform = useStore((s) => s.status?.terraform ?? true);
  useEffect(() => () => running.current?.abort(), []);

  const start = async () => {
    const controller = new AbortController();
    running.current = controller;
    setBusy(true);
    setError(null);
    setLog([]);
    try {
      const version = await api.fetchSchema(module ? { module: module.source, version: module.version } : { ref: provider }, (line) => setLog((l) => [...l.slice(-30), line]), controller.signal);
      onDone?.(version);
      useStore.setState((s) => ({ schemaEpoch: s.schemaEpoch + 1 }));
    } catch (e) {
      if (!controller.signal.aborted) setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="fetch">
      <p>
        {reason ?? (module ? (
          <>What <span className="mono">{module.source}</span> accepts and returns is not known yet.</>
        ) : (
          <>The schema for <span className="mono">{provider}</span> is not on this computer yet.</>
        ))}
      </p>
      {!terraform && (
        <p className="error-text">
          Fetching needs Terraform.{" "}
          <a href="https://developer.hashicorp.com/terraform/install" target="_blank" rel="noreferrer">Install it</a>, then restart Vishwakarma.
        </p>
      )}
      {busy ? (
        <>
          <progress aria-label="Fetching schema" />
          <button onClick={() => running.current?.abort()}>Stop</button>
        </>
      ) : (
        <button className="primary" disabled={!terraform} onClick={() => void start()}>
          {error ? "Try again" : module ? "Read the module" : "Fetch schema"}
        </button>
      )}
      {busy && <small className="hint">{log[log.length - 1] ?? (module ? "Starting." : "Starting. Large providers take a minute or two.")}</small>}
      {error && <pre className="error-text">{error}</pre>}
    </div>
  );
}
