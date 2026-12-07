import { useState } from "react";
import { useAuth } from "../context/AuthContext";
import { getLatestVersion } from "../hooks/useSimConfig";
import type {
  CohortSpec,
  StrategyCatalog,
  StrategyParamSpec,
} from "../types/Strategy";

interface StrategySocietyBuilderProps {
  cohorts: CohortSpec[];
  catalog: StrategyCatalog;
  isRunning: boolean;
  onOpenAlphaStudio: (editStrategyId?: string) => void;
  onAddCohort: () => void;
  onSelectStrategy: (cohortId: string, selectionValue: string) => void;
  onUpdateCohort: (id: string, patch: Partial<CohortSpec>) => void;
  onUpdateCohortParam: (
    id: string,
    paramKey: string,
    bound: "min" | "max",
    value: number
  ) => void;
  onRemoveCohort: (id: string) => void;
}

export function StrategySocietyBuilder({
  cohorts,
  catalog,
  isRunning,
  onOpenAlphaStudio,
  onAddCohort,
  onSelectStrategy,
  onUpdateCohort,
  onUpdateCohortParam,
  onRemoveCohort,
}: StrategySocietyBuilderProps) {
  const { user } = useAuth();
  const [expandedIds, setExpandedIds] = useState<Record<string, boolean>>({});

  const toggleExpand = (id: string) => {
    setExpandedIds((prev) => ({ ...prev, [id]: !prev[id] }));
  };

  const getParamSpecsForCohort = (c: CohortSpec): StrategyParamSpec[] => {
    if (c.visibility === "blackbox") return [];
    if (c.customVersionId) {
      for (const m of catalog.mine) {
        const ver = m.versions?.find((v) => v.id === c.customVersionId);
        if (ver) return ver.paramSchema ?? [];
      }
      return [];
    }
    const builtin = catalog.builtin.find((b) => b.type === c.strategyType);
    return builtin?.params ?? [];
  };

  const getSelectValue = (c: CohortSpec): string => {
    if (c.customVersionId) {
      return `${c.visibility === "blackbox" ? "blackbox" : "own"}:${c.customVersionId}`;
    }
    return c.strategyType;
  };

  const totalAgents = cohorts.reduce((acc, c) => acc + (c.agentCount || 0), 0);

  return (
    <section className="society-builder">
      <div className="society-header">
        <div className="society-title-group">
          <h3>BROKER STRATEGY SOCIETY</h3>
          <span className="society-badge">{cohorts.length} Cohorts</span>
          <span className="society-badge">{totalAgents} Agents</span>
        </div>

        <div className="society-actions">
          <button
            type="button"
            className="btn-alpha-studio"
            disabled={!user}
            title={
              !user
                ? "Sign in with Google to write AegisScript alphas"
                : "Open AegisScript Alpha IDE"
            }
            onClick={() => onOpenAlphaStudio()}
          >
            + Custom Alpha Studio
          </button>
          <button
            type="button"
            className="btn-add-cohort"
            disabled={isRunning}
            onClick={onAddCohort}
          >
            + Add Cohort
          </button>
        </div>
      </div>

      {/* Column Headers for Fast Scanning */}
      <div className="cohort-table-head">
        <span>Cohort Label</span>
        <span>Strategy / Alpha</span>
        <span>Agents</span>
        <span>Capital Range (₹)</span>
        <span style={{ textAlign: "right" }}>Actions</span>
      </div>

      <div className="cohorts-list">
        {cohorts.map((cohort, idx) => {
          const rowKey = cohort.id || `cohort-${idx}`;
          const paramSpecs = getParamSpecsForCohort(cohort);
          const isBlackbox = cohort.visibility === "blackbox";
          const isExpanded = Boolean(expandedIds[rowKey]);
          const ownedStrategy =
            cohort.visibility === "own" && cohort.customVersionId
              ? catalog.mine.find((m) =>
                  m.versions?.some((v) => v.id === cohort.customVersionId)
                )
              : undefined;

          return (
            <div
              key={rowKey}
              className={`cohort-row-card ${isBlackbox ? "cohort-row-card--blackbox" : ""} ${
                cohort.visibility === "own" ? "cohort-row-card--custom" : ""
              }`}
            >
              <div className="cohort-main-row">
                <input
                  type="text"
                  className="cohort-name-input"
                  value={cohort.name}
                  disabled={isRunning}
                  onChange={(e) => onUpdateCohort(cohort.id, { name: e.target.value })}
                  placeholder="Cohort Label"
                />

                <div className="cohort-strategy-cell">
                  <select
                    className="cohort-strategy-select"
                    value={getSelectValue(cohort)}
                    disabled={isRunning}
                    onChange={(e) => onSelectStrategy(cohort.id, e.target.value)}
                  >
                    <optgroup label="Built-In Market Archetypes">
                      {catalog.builtin.map((b) => (
                        <option key={`builtin-${b.type}`} value={b.type}>
                          {b.label}
                        </option>
                      ))}
                    </optgroup>

                    {catalog.mine.length > 0 && (
                      <optgroup label="My Custom Alphas (AegisScript)">
                        {catalog.mine.map((m) => {
                          const latest = getLatestVersion(m);
                          if (!latest) return null;
                          return (
                            <option key={`own-${latest.id}`} value={`own:${latest.id}`}>
                              {m.name} (v{latest.versionNum})
                            </option>
                          );
                        })}
                      </optgroup>
                    )}

                    {catalog.blackboxOpponents.length > 0 && (
                      <optgroup label="Black-Box Opponents (Hidden Code)">
                        {catalog.blackboxOpponents.map((bb) => (
                          <option
                            key={`bb-${bb.latestVersionId}`}
                            value={`blackbox:${bb.latestVersionId}`}
                          >
                            [Black-Box] {bb.name} (@{bb.ownerUsername || "community"})
                          </option>
                        ))}
                      </optgroup>
                    )}
                  </select>

                  {ownedStrategy && (
                    <button
                      type="button"
                      className="btn-edit-dsl"
                      disabled={isRunning}
                      onClick={() => onOpenAlphaStudio(ownedStrategy.id)}
                      title="Edit AegisScript source code"
                    >
                      Code
                    </button>
                  )}
                </div>

                <input
                  type="number"
                  className="cohort-num-input"
                  min={1}
                  max={2000}
                  value={cohort.agentCount}
                  disabled={isRunning}
                  onChange={(e) =>
                    onUpdateCohort(cohort.id, {
                      agentCount: Math.max(1, Number(e.target.value) || 1),
                    })
                  }
                />

                <div className="cohort-cap-pair">
                  <input
                    type="number"
                    className="cohort-num-input"
                    min={100}
                    step={1000}
                    value={cohort.minCapitalRupees}
                    disabled={isRunning}
                    onChange={(e) =>
                      onUpdateCohort(cohort.id, {
                        minCapitalRupees: Math.max(0, Number(e.target.value) || 0),
                      })
                    }
                  />
                  <span className="cap-sep">to</span>
                  <input
                    type="number"
                    className="cohort-num-input"
                    min={100}
                    step={1000}
                    value={cohort.maxCapitalRupees}
                    disabled={isRunning}
                    onChange={(e) =>
                      onUpdateCohort(cohort.id, {
                        maxCapitalRupees: Math.max(0, Number(e.target.value) || 0),
                      })
                    }
                  />
                </div>

                <div className="cohort-row-actions">
                  {isBlackbox ? (
                    <span className="blackbox-pill" title="Code & bounds hidden on gateway">
                      Locked
                    </span>
                  ) : (
                    paramSpecs.length > 0 && (
                      <button
                        type="button"
                        className={`btn-tune-params ${isExpanded ? "active" : ""}`}
                        onClick={() => toggleExpand(rowKey)}
                      >
                        Params ({paramSpecs.length}) {isExpanded ? "▴" : "▾"}
                      </button>
                    )
                  )}

                  <button
                    type="button"
                    className="btn-remove-cohort"
                    disabled={isRunning || cohorts.length <= 1}
                    onClick={() => onRemoveCohort(cohort.id)}
                    title="Remove cohort"
                  >
                    ×
                  </button>
                </div>
              </div>

              {isExpanded && !isBlackbox && paramSpecs.length > 0 && (
                <div className="cohort-params-drawer">
                  {paramSpecs.map((spec) => {
                    const current = cohort.params[spec.key] ?? {
                      min: spec.defaultMin,
                      max: spec.defaultMax,
                    };
                    return (
                      <div key={`${rowKey}-${spec.key}`} className="param-range-chip">
                        <span className="param-label">
                          {spec.label} <small>({spec.unit})</small>
                        </span>
                        <div className="param-inputs">
                          <input
                            type="number"
                            step={spec.step || 1}
                            min={spec.absMin}
                            max={spec.absMax}
                            value={current.min}
                            disabled={isRunning}
                            onChange={(e) =>
                              onUpdateCohortParam(
                                cohort.id,
                                spec.key,
                                "min",
                                Number(e.target.value)
                              )
                            }
                          />
                          <span>–</span>
                          <input
                            type="number"
                            step={spec.step || 1}
                            min={spec.absMin}
                            max={spec.absMax}
                            value={current.max}
                            disabled={isRunning}
                            onChange={(e) =>
                              onUpdateCohortParam(
                                cohort.id,
                                spec.key,
                                "max",
                                Number(e.target.value)
                              )
                            }
                          />
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          );
        })}
      </div>
    </section>
  );
}