import type { InstanceView, Wire } from "../types";

interface InstanceListProps {
  instances: InstanceView[];
  selectedName: string;
  checkedNames: Set<string>;
  search: string;
  wireFilter: Wire | "all";
  onSearchChange: (v: string) => void;
  onWireFilterChange: (w: Wire | "all") => void;
  onSelect: (name: string) => void;
  onToggleCheck: (name: string) => void;
  onCheckAllVisible: () => void;
  onClearChecks: () => void;
}

const WIRE_FILTERS: Array<Wire | "all"> = ["all", "chat", "responses", "anthropic"];

export function InstanceList({
  instances,
  selectedName,
  checkedNames,
  search,
  wireFilter,
  onSearchChange,
  onWireFilterChange,
  onSelect,
  onToggleCheck,
  onCheckAllVisible,
  onClearChecks,
}: InstanceListProps) {
  return (
    <aside className="sidebar">
      <div className="sidebar-controls">
        <input
          type="text"
          className="input"
          placeholder="Search instance or type..."
          value={search}
          onChange={(e) => onSearchChange(e.target.value)}
        />
        <div className="filter-pills">
          {WIRE_FILTERS.map((w) => (
            <button
              key={w}
              type="button"
              className={`pill ${wireFilter === w ? "active" : ""}`}
              onClick={() => onWireFilterChange(w)}
            >
              {w}
            </button>
          ))}
        </div>
        <div className="check-actions">
          <span className="muted">
            {instances.length} shown · {checkedNames.size} selected
          </span>
          <div className="btn-row">
            <button type="button" className="btn-link" onClick={onCheckAllVisible}>
              Select all
            </button>
            <button type="button" className="btn-link" onClick={onClearChecks}>
              Clear
            </button>
          </div>
        </div>
      </div>

      <div className="instance-items">
        {instances.length === 0 && (
          <div className="empty-hint">No matching instances</div>
        )}
        {instances.map((inst) => (
          <div
            key={inst.name}
            className={`instance-card ${selectedName === inst.name ? "selected" : ""}`}
            onClick={() => onSelect(inst.name)}
          >
            <div className="instance-row">
              <label
                className="instance-title"
                onClick={(e) => e.stopPropagation()}
              >
                <input
                  type="checkbox"
                  checked={checkedNames.has(inst.name)}
                  onChange={() => onToggleCheck(inst.name)}
                />
                <span
                  className={`dot ${inst.has_secret ? "ok" : "err"}`}
                  title={inst.has_secret ? "API key ready" : inst.secret_error || "Secret missing"}
                />
                <span className="instance-name">{inst.name}</span>
              </label>
              <span className="type-tag">{inst.type}</span>
            </div>
            <div className="wire-badges">
              {inst.wires.map((w) => (
                <span key={w} className="wire-badge">
                  {w}
                </span>
              ))}
              {inst.has_proxy && <span className="proxy-badge">proxy</span>}
            </div>
          </div>
        ))}
      </div>
    </aside>
  );
}
