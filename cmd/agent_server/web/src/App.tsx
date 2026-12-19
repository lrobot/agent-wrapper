import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { fetchHealth, fetchInstances, fetchModels, reloadConfig, runProbe } from "./api";
import { HistoryTable } from "./components/HistoryTable";
import { InstanceList } from "./components/InstanceList";
import { TesterPanel } from "./components/TesterPanel";
import type {
  BrokenInstanceView,
  HealthResponse,
  InstanceView,
  ProxyMode,
  TestResult,
  Wire,
} from "./types";

type ActiveTab = "single" | "batch" | "history";

const TOKEN_STORAGE_KEY = "agent_server_token";

export function App() {
  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [instances, setInstances] = useState<InstanceView[]>([]);
  const [broken, setBroken] = useState<BrokenInstanceView[]>([]);
  const [loadError, setLoadError] = useState("");
  const [token, setToken] = useState(() => sessionStorage.getItem(TOKEN_STORAGE_KEY) || "");
  const [proxyMode, setProxyMode] = useState<ProxyMode>("auto");
  const [search, setSearch] = useState("");
  const [wireFilter, setWireFilter] = useState<Wire | "all">("all");
  const [selectedName, setSelectedName] = useState("");
  const [checkedNames, setCheckedNames] = useState<Set<string>>(new Set());
  const [activeTab, setActiveTab] = useState<ActiveTab>("single");
  const [history, setHistory] = useState<TestResult[]>([]);

  // Batch test settings & state
  const [batchWire, setBatchWire] = useState<Wire | "primary">("primary");
  const [batchModel, setBatchModel] = useState("");
  const [batchPrompt, setBatchPrompt] = useState("Reply with a single word: pong");
  const [batchStream, setBatchStream] = useState(true);
  const [batchMaxTokens, setBatchMaxTokens] = useState(32);
  const [batchConcurrency, setBatchConcurrency] = useState(3);
  const [batchTimeoutSec, setBatchTimeoutSec] = useState(30);
  const [batchRunning, setBatchRunning] = useState(false);
  const [batchResults, setBatchResults] = useState<TestResult[]>([]);
  const batchAbortRef = useRef<AbortController | null>(null);

  const loadAll = useCallback(async (tok?: string) => {
    const activeToken = tok ?? token;
    try {
      const h = await fetchHealth(activeToken);
      setHealth(h);
    } catch (err) {
      setLoadError(`Health check failed: ${(err as Error).message}`);
      return;
    }
    try {
      const resp = await fetchInstances(activeToken);
      setInstances(resp.instances);
      setBroken(resp.broken ?? []);
      setLoadError(resp.load_error || "");
      setSelectedName((prev) => {
        if (prev && resp.instances.some((i) => i.name === prev)) return prev;
        return resp.instances[0]?.name || "";
      });
    } catch (err) {
      setLoadError((err as Error).message);
    }
  }, [token]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  function handleTokenChange(val: string) {
    setToken(val);
    if (val) sessionStorage.setItem(TOKEN_STORAGE_KEY, val);
    else sessionStorage.removeItem(TOKEN_STORAGE_KEY);
  }

  async function handleReload() {
    try {
      await reloadConfig(token);
      await loadAll();
    } catch (err) {
      setLoadError(`Reload failed: ${(err as Error).message}`);
    }
  }

  const filteredInstances = useMemo(() => {
    const q = search.trim().toLowerCase();
    return instances.filter((inst) => {
      if (wireFilter !== "all" && !inst.wires.includes(wireFilter)) return false;
      if (!q) return true;
      return inst.name.toLowerCase().includes(q) || inst.type.toLowerCase().includes(q);
    });
  }, [instances, search, wireFilter]);

  const selectedInstance = useMemo(
    () => instances.find((i) => i.name === selectedName),
    [instances, selectedName],
  );

  function toggleCheck(name: string) {
    setCheckedNames((prev) => {
      const next = new Set(prev);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });
  }

  function appendHistory(item: TestResult) {
    setHistory((prev) => [item, ...prev]);
  }

  async function handleBatchRun() {
    const targets = checkedNames.size > 0
      ? instances.filter((i) => checkedNames.has(i.name))
      : filteredInstances;

    if (targets.length === 0) return;
    setBatchRunning(true);
    setBatchResults([]);
    const controller = new AbortController();
    batchAbortRef.current = controller;

    const queue = [...targets];
    const limit = Math.max(1, Math.min(16, batchConcurrency || 3));

    async function worker() {
      while (queue.length > 0 && !controller.signal.aborted) {
        const inst = queue.shift();
        if (!inst) break;
        const chosenWire: Wire | undefined = batchWire === "primary"
          ? (inst.primary_wire && inst.wires.includes(inst.primary_wire) ? inst.primary_wire : inst.wires[0])
          : (inst.wires.includes(batchWire) ? batchWire : undefined);

        if (!chosenWire) {
          const skip: TestResult = {
            id: `${Date.now()}-${inst.name}`,
            timestamp: new Date().toISOString(),
            instance: inst.name,
            wire: batchWire === "primary" ? "chat" : batchWire,
            model: batchModel || "-",
            stream: batchStream,
            proxyModeRequested: proxyMode,
            proxyModeUsed: "-",
            status: 0,
            ok: false,
            upstreamTtfbMs: null,
            clientTtfbMs: null,
            ttftMs: null,
            totalMs: 0,
            outputTokens: null,
            inputTokens: null,
            tps: null,
            outputText: "",
            rawOutput: "",
            error: `wire ${batchWire} not enabled`,
          };
          setBatchResults((prev) => [...prev, skip]);
          appendHistory(skip);
          continue;
        }

        let targetModel = batchModel.trim() || inst.models?.[0] || "";
        if (!targetModel && inst.has_secret) {
          try {
            const m = await fetchModels(inst.name, proxyMode, token);
            targetModel = m.models[0] || "";
          } catch {
            // Fall through with empty model error below.
          }
        }
        if (!targetModel) {
          const miss: TestResult = {
            id: `${Date.now()}-${inst.name}`,
            timestamp: new Date().toISOString(),
            instance: inst.name,
            wire: chosenWire,
            model: "-",
            stream: batchStream,
            proxyModeRequested: proxyMode,
            proxyModeUsed: "-",
            status: 0,
            ok: false,
            upstreamTtfbMs: null,
            clientTtfbMs: null,
            ttftMs: null,
            totalMs: 0,
            outputTokens: null,
            inputTokens: null,
            tps: null,
            outputText: "",
            rawOutput: "",
            error: "no model configured or discovered",
          };
          setBatchResults((prev) => [...prev, miss]);
          appendHistory(miss);
          continue;
        }

        const res = await runProbe({
          instance: inst.name,
          wire: chosenWire,
          model: targetModel,
          prompt: batchPrompt,
          stream: batchStream,
          maxTokens: batchMaxTokens,
          proxyMode,
          timeoutMs: Math.max(1, batchTimeoutSec) * 1000,
          token,
          signal: controller.signal,
        });
        setBatchResults((prev) => [...prev, res]);
        appendHistory(res);
      }
    }

    await Promise.all(Array.from({ length: Math.min(limit, targets.length) }, () => worker()));
    batchAbortRef.current = null;
    setBatchRunning(false);
  }

  return (
    <div className="app-shell">
      <header className="topbar">
        <div className="brand">
          <span className="brand-title">agent_server</span>
          <span className="brand-sub">
            {health ? `v${health.version} · ${instances.length} instances` : "connecting..."}
          </span>
        </div>

        <div className="topbar-controls">
          <label className="inline-field">
            <span>Proxy</span>
            <select
              className="select"
              value={proxyMode}
              onChange={(e) => setProxyMode(e.target.value as ProxyMode)}
            >
              <option value="auto">auto</option>
              <option value="direct">direct</option>
              <option value="global">
                global{health?.has_global_proxy ? "" : " (unset)"}
              </option>
            </select>
          </label>

          {health?.auth_required && (
            <label className="inline-field">
              <span>Token</span>
              <input
                type="password"
                className="input short"
                placeholder="access token"
                value={token}
                onChange={(e) => handleTokenChange(e.target.value)}
              />
            </label>
          )}

          <button type="button" className="btn" onClick={handleReload}>
            Reload
          </button>
        </div>
      </header>

      {loadError && <div className="alert err top-alert">{loadError}</div>}

      <div className="workspace">
        <InstanceList
          instances={filteredInstances}
          selectedName={selectedName}
          checkedNames={checkedNames}
          search={search}
          wireFilter={wireFilter}
          onSearchChange={setSearch}
          onWireFilterChange={setWireFilter}
          onSelect={(name) => {
            setSelectedName(name);
            setActiveTab("single");
          }}
          onToggleCheck={toggleCheck}
          onCheckAllVisible={() =>
            setCheckedNames(new Set(filteredInstances.map((i) => i.name)))
          }
          onClearChecks={() => setCheckedNames(new Set())}
        />

        <main className="main-area">
          <div className="tabs">
            <button
              type="button"
              className={`tab ${activeTab === "single" ? "active" : ""}`}
              onClick={() => setActiveTab("single")}
            >
              Single Test
            </button>
            <button
              type="button"
              className={`tab ${activeTab === "batch" ? "active" : ""}`}
              onClick={() => setActiveTab("batch")}
            >
              Batch Benchmark
            </button>
            <button
              type="button"
              className={`tab ${activeTab === "history" ? "active" : ""}`}
              onClick={() => setActiveTab("history")}
            >
              History ({history.length})
            </button>
          </div>

          {activeTab === "single" && (
            <TesterPanel
              instance={selectedInstance}
              proxyMode={proxyMode}
              token={token}
              onResult={appendHistory}
            />
          )}

          {activeTab === "batch" && (
            <>
              <section className="panel">
                <div className="panel-header">
                  <div>
                    <h3>Batch Benchmark</h3>
                    <div className="muted small">
                      Targets:{" "}
                      {checkedNames.size > 0
                        ? `${checkedNames.size} checked instances`
                        : `${filteredInstances.length} visible instances`}
                    </div>
                  </div>
                  {batchRunning ? (
                    <button
                      type="button"
                      className="btn danger"
                      onClick={() => batchAbortRef.current?.abort()}
                    >
                      Abort
                    </button>
                  ) : (
                    <button
                      type="button"
                      className="btn primary"
                      onClick={handleBatchRun}
                    >
                      Run Batch
                    </button>
                  )}
                </div>

                <div className="form-row-inline">
                  <label className="inline-field">
                    <span>Wire</span>
                    <select
                      className="select"
                      value={batchWire}
                      onChange={(e) => setBatchWire(e.target.value as Wire | "primary")}
                    >
                      <option value="primary">primary / first</option>
                      <option value="chat">chat</option>
                      <option value="responses">responses</option>
                      <option value="anthropic">anthropic</option>
                    </select>
                  </label>
                  <label className="inline-field">
                    <span>Model override</span>
                    <input
                      type="text"
                      className="input mono"
                      placeholder="auto (first static or /models)"
                      value={batchModel}
                      onChange={(e) => setBatchModel(e.target.value)}
                    />
                  </label>
                  <label className="checkbox-label">
                    <input
                      type="checkbox"
                      checked={batchStream}
                      onChange={(e) => setBatchStream(e.target.checked)}
                    />
                    Stream
                  </label>
                  <label className="inline-field">
                    <span>max_tokens</span>
                    <input
                      type="number"
                      className="input short"
                      min={1}
                      value={batchMaxTokens}
                      onChange={(e) => setBatchMaxTokens(Number(e.target.value) || 32)}
                    />
                  </label>
                  <label className="inline-field">
                    <span>Concurrency</span>
                    <input
                      type="number"
                      className="input short"
                      min={1}
                      max={16}
                      value={batchConcurrency}
                      onChange={(e) => setBatchConcurrency(Number(e.target.value) || 3)}
                    />
                  </label>
                  <label className="inline-field">
                    <span>Timeout (s)</span>
                    <input
                      type="number"
                      className="input short"
                      min={5}
                      value={batchTimeoutSec}
                      onChange={(e) => setBatchTimeoutSec(Number(e.target.value) || 30)}
                    />
                  </label>
                </div>

                <div className="field">
                  <label>Prompt</label>
                  <input
                    type="text"
                    className="input"
                    value={batchPrompt}
                    onChange={(e) => setBatchPrompt(e.target.value)}
                  />
                </div>
              </section>

              <HistoryTable
                items={batchResults}
                title="Batch Results"
                showExport
              />
            </>
          )}

          {activeTab === "history" && (
            <HistoryTable
              items={history}
              title="Session History"
              showExport
              onClear={() => setHistory([])}
            />
          )}

          {broken.length > 0 && (
            <details className="raw-details">
              <summary>{broken.length} broken instances skipped</summary>
              <ul className="broken-list">
                {broken.map((b) => (
                  <li key={b.name}>
                    <span className="mono">{b.name}</span>: {b.reason}
                  </li>
                ))}
              </ul>
            </details>
          )}
        </main>
      </div>
    </div>
  );
}
