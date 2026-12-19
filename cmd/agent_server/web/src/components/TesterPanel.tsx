import { useEffect, useMemo, useRef, useState } from "react";
import { fetchModels, proxyPathFor, runProbe } from "../api";
import type { InstanceView, ProxyMode, TestResult, Wire } from "../types";

interface TesterPanelProps {
  instance?: InstanceView;
  proxyMode: ProxyMode;
  token?: string;
  onResult: (r: TestResult) => void;
}

export function TesterPanel({
  instance,
  proxyMode,
  token,
  onResult,
}: TesterPanelProps) {
  const [wire, setWire] = useState<Wire>("chat");
  const [model, setModel] = useState("");
  const [fetchedModels, setFetchedModels] = useState<string[]>([]);
  const [modelsLoading, setModelsLoading] = useState(false);
  const [modelsError, setModelsError] = useState("");
  const [prompt, setPrompt] = useState("Reply with a single word: pong");
  const [systemPrompt, setSystemPrompt] = useState("");
  const [stream, setStream] = useState(true);
  const [maxTokens, setMaxTokens] = useState(64);
  const [temperature, setTemperature] = useState("");
  const [useRawBody, setUseRawBody] = useState(false);
  const [rawBody, setRawBody] = useState("");
  const [running, setRunning] = useState(false);
  const [liveText, setLiveText] = useState("");
  const [liveRaw, setLiveRaw] = useState("");
  const [result, setResult] = useState<TestResult | null>(null);
  const [copied, setCopied] = useState("");
  const abortRef = useRef<AbortController | null>(null);

  useEffect(() => {
    if (!instance) return;
    const preferred = instance.primary_wire && instance.wires.includes(instance.primary_wire)
      ? instance.primary_wire
      : instance.wires[0];
    if (preferred) setWire(preferred);
    setFetchedModels([]);
    setModelsError("");
    if (instance.models && instance.models.length > 0) {
      setModel(instance.models[0]);
    } else {
      setModel("");
    }
  }, [instance?.name]);

  const modelSuggestions = useMemo(() => {
    const all = new Set<string>([
      ...(instance?.models ?? []),
      ...fetchedModels,
    ]);
    return Array.from(all).sort();
  }, [instance?.models, fetchedModels]);

  const fullGatewayUrl = useMemo(() => {
    if (!instance) return "";
    return `${window.location.origin}${proxyPathFor(instance.name, wire)}`;
  }, [instance, wire]);

  const curlSnippet = useMemo(() => {
    if (!instance) return "";
    const payload = wire === "responses"
      ? { model: model || "MODEL", input: prompt, stream }
      : { model: model || "MODEL", messages: [{ role: "user", content: prompt }], stream, max_tokens: maxTokens };
    return `curl -N "${fullGatewayUrl}" \\\n  -H "Content-Type: application/json" \\\n  -d '${JSON.stringify(payload)}'`;
  }, [instance, wire, model, prompt, stream, maxTokens, fullGatewayUrl]);

  async function handleFetchModels() {
    if (!instance) return;
    setModelsLoading(true);
    setModelsError("");
    try {
      const res = await fetchModels(instance.name, proxyMode, token);
      setFetchedModels(res.models);
      if (!model && res.models.length > 0) {
        setModel(res.models[0]);
      }
    } catch (err) {
      setModelsError((err as Error).message);
    } finally {
      setModelsLoading(false);
    }
  }

  async function handleRun() {
    if (!instance) return;
    if (!useRawBody && !model.trim()) {
      setResult(null);
      setLiveText("");
      setModelsError("Please enter or fetch a model ID first.");
      return;
    }
    setModelsError("");
    setRunning(true);
    setLiveText("");
    setLiveRaw("");
    setResult(null);
    const controller = new AbortController();
    abortRef.current = controller;

    const tempVal = temperature.trim() === "" ? undefined : Number(temperature);
    const r = await runProbe({
      instance: instance.name,
      wire,
      model: model.trim(),
      prompt,
      systemPrompt,
      stream,
      maxTokens,
      temperature: tempVal,
      rawBody: useRawBody ? rawBody : undefined,
      proxyMode,
      token,
      signal: controller.signal,
      onText: (t) => setLiveText(t),
      onRaw: (raw) => setLiveRaw(raw),
    });
    abortRef.current = null;
    setResult(r);
    onResult(r);
    setRunning(false);
  }

  function handleAbort() {
    abortRef.current?.abort();
  }

  function copyText(label: string, value: string) {
    navigator.clipboard.writeText(value).then(() => {
      setCopied(label);
      window.setTimeout(() => setCopied(""), 1500);
    }).catch(() => {});
  }

  if (!instance) {
    return (
      <section className="panel">
        <div className="empty-hint">Select an instance from the left sidebar to test</div>
      </section>
    );
  }

  return (
    <section className="panel">
      <div className="panel-header">
        <div>
          <h3>
            {instance.name} <span className="type-tag">{instance.type}</span>
          </h3>
          <div className="gateway-url-row">
            <code className="url-code">{fullGatewayUrl}</code>
            <button
              type="button"
              className="btn-link"
              onClick={() => copyText("url", fullGatewayUrl)}
            >
              {copied === "url" ? "Copied" : "Copy URL"}
            </button>
            <button
              type="button"
              className="btn-link"
              onClick={() => copyText("curl", curlSnippet)}
            >
              {copied === "curl" ? "Copied" : "Copy curl"}
            </button>
          </div>
        </div>
        <div className="btn-row">
          {running ? (
            <button type="button" className="btn danger" onClick={handleAbort}>
              Stop
            </button>
          ) : (
            <button
              type="button"
              className="btn primary"
              disabled={!instance.has_secret}
              onClick={handleRun}
            >
              Run Test
            </button>
          )}
        </div>
      </div>

      {!instance.has_secret && (
        <div className="alert err">
          API key unavailable: {instance.secret_error || "missing secret"}
        </div>
      )}

      <div className="form-grid">
        <div className="field">
          <label>Wire</label>
          <div className="wire-selector">
            {instance.wires.map((w) => (
              <button
                key={w}
                type="button"
                className={`pill ${wire === w ? "active" : ""}`}
                onClick={() => setWire(w)}
              >
                {w}
                <span className="auth-sub">{instance.auth_modes[w] || "bearer"}</span>
              </button>
            ))}
          </div>
        </div>

        <div className="field grow">
          <label>Model</label>
          <div className="model-row">
            <input
              type="text"
              className="input mono"
              list={`models-${instance.name}`}
              value={model}
              onChange={(e) => setModel(e.target.value)}
              placeholder="Enter model ID or click Fetch /models"
            />
            <datalist id={`models-${instance.name}`}>
              {modelSuggestions.map((m) => (
                <option key={m} value={m} />
              ))}
            </datalist>
            <button
              type="button"
              className="btn"
              disabled={modelsLoading || !instance.has_secret}
              onClick={handleFetchModels}
            >
              {modelsLoading ? "Loading..." : "Fetch /models"}
            </button>
          </div>
          {modelsError && <div className="err-text small">{modelsError}</div>}
          {fetchedModels.length > 0 && (
            <div className="muted small">
              {fetchedModels.length} models loaded (select from input dropdown)
            </div>
          )}
        </div>
      </div>

      <div className="form-row-inline">
        <label className="checkbox-label">
          <input
            type="checkbox"
            checked={stream}
            onChange={(e) => setStream(e.target.checked)}
          />
          Stream (measure TTFT)
        </label>
        <label className="inline-field">
          <span>max_tokens</span>
          <input
            type="number"
            className="input short"
            min={1}
            value={maxTokens}
            onChange={(e) => setMaxTokens(Number(e.target.value) || 64)}
          />
        </label>
        <label className="inline-field">
          <span>temperature</span>
          <input
            type="text"
            className="input short"
            placeholder="default"
            value={temperature}
            onChange={(e) => setTemperature(e.target.value)}
          />
        </label>
        <label className="checkbox-label">
          <input
            type="checkbox"
            checked={useRawBody}
            onChange={(e) => setUseRawBody(e.target.checked)}
          />
          Raw JSON body
        </label>
      </div>

      {useRawBody ? (
        <div className="field">
          <label>Raw JSON Request Body</label>
          <textarea
            className="textarea mono"
            rows={6}
            value={rawBody}
            onChange={(e) => setRawBody(e.target.value)}
            placeholder='{"model":"...","messages":[{"role":"user","content":"ping"}],"stream":true}'
          />
        </div>
      ) : (
        <>
          <div className="field">
            <label>System Prompt (optional)</label>
            <input
              type="text"
              className="input"
              value={systemPrompt}
              onChange={(e) => setSystemPrompt(e.target.value)}
              placeholder="Optional system instruction"
            />
          </div>
          <div className="field">
            <label>Prompt</label>
            <textarea
              className="textarea"
              rows={3}
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
            />
          </div>
        </>
      )}

      {(result || running) && (
        <div className="metrics-grid">
          <div className="metric-card">
            <span className="metric-label">Status</span>
            <span className={`metric-value ${result ? (result.ok ? "ok" : "err") : ""}`}>
              {running && !result ? "..." : result?.status || "ERR"}
            </span>
          </div>
          <div className="metric-card">
            <span className="metric-label">Upstream TTFB</span>
            <span className="metric-value mono">
              {result?.upstreamTtfbMs !== null && result?.upstreamTtfbMs !== undefined
                ? `${result.upstreamTtfbMs} ms`
                : "-"}
            </span>
          </div>
          <div className="metric-card">
            <span className="metric-label">TTFT</span>
            <span className="metric-value mono">
              {result?.ttftMs !== null && result?.ttftMs !== undefined
                ? `${result.ttftMs} ms`
                : "-"}
            </span>
          </div>
          <div className="metric-card">
            <span className="metric-label">Total</span>
            <span className="metric-value mono">
              {result ? `${result.totalMs} ms` : running ? "running" : "-"}
            </span>
          </div>
          <div className="metric-card">
            <span className="metric-label">Tokens / Speed</span>
            <span className="metric-value mono">
              {result?.outputTokens !== null && result?.outputTokens !== undefined
                ? `${result.outputTokens} tok${result.tps !== null ? ` · ${result.tps} t/s` : ""}`
                : "-"}
            </span>
          </div>
          <div className="metric-card">
            <span className="metric-label">Proxy Used</span>
            <span className="metric-value">{result?.proxyModeUsed || "-"}</span>
          </div>
        </div>
      )}

      {result?.error && <div className="alert err">{result.error}</div>}

      {(liveText || running) && (
        <div className="output-box">
          <div className="output-label">Response Output</div>
          <pre className="output-pre">{liveText || (running ? "Waiting for tokens..." : "")}</pre>
        </div>
      )}

      {liveRaw && (
        <details className="raw-details">
          <summary>Raw SSE / JSON payload ({liveRaw.length} bytes)</summary>
          <pre className="output-pre mono small">{liveRaw}</pre>
        </details>
      )}
    </section>
  );
}
