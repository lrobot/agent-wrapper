import { useMemo } from "react";
import { exportHistoryJSON } from "../api";
import type { TestResult } from "../types";

interface HistoryTableProps {
  items: TestResult[];
  title?: string;
  onClear?: () => void;
  showExport?: boolean;
}

export function HistoryTable({
  items,
  title = "Results",
  onClear,
  showExport = false,
}: HistoryTableProps) {
  const sorted = useMemo(() => {
    return [...items].sort((a, b) => {
      if (a.ok !== b.ok) return a.ok ? -1 : 1;
      const ta = a.ttftMs ?? a.totalMs ?? Number.MAX_SAFE_INTEGER;
      const tb = b.ttftMs ?? b.totalMs ?? Number.MAX_SAFE_INTEGER;
      return ta - tb;
    });
  }, [items]);

  return (
    <section className="panel">
      <div className="panel-header">
        <h3>
          {title} ({items.length})
        </h3>
        <div className="btn-row">
          {showExport && (
            <button
              type="button"
              className="btn"
              disabled={items.length === 0}
              onClick={() => exportHistoryJSON(items)}
            >
              Export JSON
            </button>
          )}
          {onClear && (
            <button
              type="button"
              className="btn"
              disabled={items.length === 0}
              onClick={onClear}
            >
              Clear
            </button>
          )}
        </div>
      </div>

      {items.length === 0 ? (
        <div className="empty-hint">No test runs yet</div>
      ) : (
        <div className="table-wrap">
          <table className="data-table">
            <thead>
              <tr>
                <th>Instance</th>
                <th>Wire</th>
                <th>Model</th>
                <th>Status</th>
                <th>Proxy</th>
                <th className="num">Up TTFB</th>
                <th className="num">TTFT</th>
                <th className="num">Total</th>
                <th className="num">Tok/s</th>
                <th>Error</th>
              </tr>
            </thead>
            <tbody>
              {sorted.map((r) => (
                <tr key={r.id}>
                  <td className="mono">{r.instance}</td>
                  <td>
                    <span className="wire-badge">{r.wire}</span>
                  </td>
                  <td className="mono">{r.model || "-"}</td>
                  <td>
                    <span className={`status-pill ${r.ok ? "ok" : "err"}`}>
                      {r.status || "ERR"}
                    </span>
                  </td>
                  <td className="muted">{r.proxyModeUsed}</td>
                  <td className="num mono">{r.upstreamTtfbMs !== null ? `${r.upstreamTtfbMs}ms` : "-"}</td>
                  <td className="num mono">{r.ttftMs !== null ? `${r.ttftMs}ms` : "-"}</td>
                  <td className="num mono">{`${r.totalMs}ms`}</td>
                  <td className="num mono">{r.tps !== null ? r.tps.toFixed(1) : "-"}</td>
                  <td className="err-text" title={r.error || ""}>
                    {r.error ? r.error.slice(0, 80) : ""}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
