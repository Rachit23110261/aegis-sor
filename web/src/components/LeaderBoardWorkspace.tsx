import { Fragment, useCallback, useEffect, useState } from "react";
import { useAuth } from "../context/AuthContext";
import type { CustomStrategyCatalogItem } from "../types/Strategy";

interface RegimeResult {
  regimeName: string;
  returnPct: number;
  sharpeRatio: number;
  sortinoRatio: number;
  maxDrawdownPct: number;
  fills: number;
}

interface EvaluationRunRecord {
  runId: string;
  evaluationDate: string;
  engineVersion: string;
  marketSeedHash: string;
  state: string;
  submissionsTotal: number;
  submissionsCompleted: number;
  publishedAt?: string;
}

interface ActiveSubmissionRecord {
  id: string;
  sourceStrategyId: string;
  sourceVersionId: string;
  strategyName: string;
  description: string;
  snapshotHash: string;
  submittedAt: string;
  expiresAt: string;
  status: "ACTIVE" | "EXPIRED" | "SUPERSEDED" | "WITHDRAWN";
  snapshot: {
    versionNum: number;
    agentCount: number;
    minCapitalRupees: number;
    maxCapitalRupees: number;
    agentParams: Record<string, { min: number; max: number }>;
  };
}

export interface LeaderboardEntry {
  rank: number;
  entryId: string;
  runId: string;
  submissionId: string;
  strategyId: string;
  versionId: string;
  versionNum: number;
  strategyName: string;
  description: string;
  ownerId: string;
  ownerUsername: string;
  snapshotHash: string;
  isShareable: boolean;
  isLiquidityProvider: boolean;
  forksCount: number;
  aegisScore: number;
  sharpeRatio: number;
  sortinoRatio: number;
  totalReturnPct: number;
  maxDrawdownPct: number;
  totalFills: number;
  winRatePct: number;
  benchmarkTicks: number;
  regimeBreakdown: RegimeResult[];
  submittedAt: string;
  expiresAt: string;
  isMine: boolean;
  alreadyForkedByMe: boolean;
}

interface LeaderboardWorkspaceProps {
  myStrategies: CustomStrategyCatalogItem[];
  onRefreshCatalog: () => Promise<void> | void;
  onDeployOpponent: (entry: LeaderboardEntry) => void;
}

function formatRemainingWindow(expiresAtIso: string): string {
  const diffMs = new Date(expiresAtIso).getTime() - Date.now();
  if (diffMs <= 0) return "Expiring on next batch";
  const totalHours = Math.floor(diffMs / 3_600_000);
  const days = Math.floor(totalHours / 24);
  const hours = totalHours % 24;
  return `${days}d ${hours}h left`;
}

export function LeaderboardWorkspace({
  myStrategies,
  onRefreshCatalog,
  onDeployOpponent,
}: LeaderboardWorkspaceProps) {
  const { user } = useAuth();

  const [latestRun, setLatestRun] = useState<EvaluationRunRecord | null>(null);
  const [entries, setEntries] = useState<LeaderboardEntry[]>([]);
  const [activeSub, setActiveSub] = useState<ActiveSubmissionRecord | null>(null);
  const [subHistory, setSubHistory] = useState<ActiveSubmissionRecord[]>([]);
  const [cooldownHours, setCooldownHours] = useState<number>(0);

  const [sortBy, setSortBy] = useState<"score" | "sharpe" | "sortino" | "return" | "drawdown">("score");
  const [selectedStratId, setSelectedStratId] = useState<string>("");
  const [agentCount, setAgentCount] = useState<number>(25);
  const [minCap, setMinCap] = useState<number>(100_000);
  const [maxCap, setMaxCap] = useState<number>(250_000);
  const [paramRanges, setParamRanges] = useState<Record<string, { min: number; max: number }>>({});

  const [submitting, setSubmitting] = useState(false);
  const [withdrawing, setWithdrawing] = useState(false);
  const [forkingSubId, setForkingSubId] = useState<string | null>(null);
  const [expandedEntryId, setExpandedEntryId] = useState<string | null>(null);
  const [showAuditHistory, setShowAuditHistory] = useState(false);
  const [toast, setToast] = useState<{ kind: "ok" | "err"; text: string } | null>(null);

  // Filter out sealed black-box forks from user's own submittable strategies
  const submittableStrategies = myStrategies.filter(
    (s: any) => !s.isCodeHidden
  );

  useEffect(() => {
    if (!selectedStratId && submittableStrategies.length > 0) {
      setSelectedStratId(submittableStrategies[0].id);
    }
  }, [submittableStrategies, selectedStratId]);

  const selectedStrategy = submittableStrategies.find((s) => s.id === selectedStratId);
  const latestVersion = selectedStrategy?.versions?.[0];

  useEffect(() => {
    if (!latestVersion?.paramSchema) {
      setParamRanges({});
      return;
    }
    const next: Record<string, { min: number; max: number }> = {};
    for (const p of latestVersion.paramSchema) {
      next[p.key] = { min: p.defaultMin, max: p.defaultMax };
    }
    setParamRanges(next);
  }, [latestVersion?.id]);

  const fetchLeaderboard = useCallback(async () => {
    try {
      const res = await fetch(`/api/leaderboard?sort=${sortBy}`, {
        credentials: "include",
      });
      if (!res.ok) return;
      const body = await res.json();
      setLatestRun(body.latestRun ?? null);
      setEntries(body.entries ?? []);
      setActiveSub(body.myActiveSubmission ?? null);
      setSubHistory(body.mySubmissionHistory ?? []);
      setCooldownHours(body.cooldownHours ?? 0);
    } catch {
      // Ignore transient network errors
    }
  }, [sortBy]);

  useEffect(() => {
    void fetchLeaderboard();
  }, [fetchLeaderboard]);

  const handleFreezeAndSubmit = async () => {
    if (!selectedStrategy || !latestVersion) return;
    setSubmitting(true);
    setToast(null);
    try {
      const res = await fetch("/api/leaderboard/submit", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({
          strategyId: selectedStrategy.id,
          versionId: latestVersion.id,
          agentCount,
          minCapitalRupees: minCap,
          maxCapitalRupees: maxCap,
          agentParams: paramRanges,
        }),
      });
      if (!res.ok) {
        throw new Error((await res.text()) || "Submission failed");
      }
      const created: ActiveSubmissionRecord = await res.json();
      setToast({
        kind: "ok",
        text: `Locked immutable snapshot (${created.snapshotHash.slice(0, 12)}…) into your 5-day arena slot. Scored in the next scheduled daily worker batch.`,
      });
      await fetchLeaderboard();
    } catch (err) {
      setToast({
        kind: "err",
        text: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setSubmitting(false);
    }
  };

  const handleWithdraw = async () => {
    setWithdrawing(true);
    setToast(null);
    try {
      const res = await fetch("/api/leaderboard/withdraw", {
        method: "POST",
        credentials: "include",
      });
      if (!res.ok) {
        throw new Error((await res.text()) || "Withdraw failed");
      }
      setToast({
        kind: "ok",
        text: "Withdrew active arena entry (append-only audit history preserved).",
      });
      await fetchLeaderboard();
    } catch (err) {
      setToast({
        kind: "err",
        text: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setWithdrawing(false);
    }
  };

  const handleForkSealed = async (entry: LeaderboardEntry) => {
    setForkingSubId(entry.submissionId);
    setToast(null);
    try {
      const res = await fetch("/api/strategies/fork", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({
          submissionId: entry.submissionId,
        }),
      });
      if (!res.ok) {
        throw new Error((await res.text()) || "Fork failed");
      }
      await Promise.all([onRefreshCatalog(), fetchLeaderboard()]);
      setToast({
        kind: "ok",
        text: `Forked "${entry.strategyName}" as a Sealed Black-Box Alpha (source code remains hidden). Deploy it in Society Setup.`,
      });
    } catch (err) {
      setToast({
        kind: "err",
        text: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setForkingSubId(null);
    }
  };

  return (
    <section className="leaderboard-workspace">
      {/* 1. Published Batch Provenance Banner */}
      <div className="panel lb-provenance-bar">
        <div className="lb-prov-left">
          <span className="pill ok">DETERMINISTIC OUT-OF-SAMPLE ARENA</span>
          {latestRun ? (
            <span className="lb-prov-meta">
              Published Batch: <strong>{latestRun.evaluationDate}</strong> • Run{" "}
              <code>{latestRun.runId.slice(0, 8)}</code> • Market Seed{" "}
              <code>{latestRun.marketSeedHash}</code> • Engine{" "}
              <code>{latestRun.engineVersion}</code>
            </span>
          ) : (
            <span className="lb-prov-meta">
              No daily batch published yet. Run{" "}
              <code>go run ./cmd/leaderboard-worker --date YYYY-MM-DD</code> to publish rankings.
            </span>
          )}
        </div>

        <button
          type="button"
          className="zoom-fit-btn"
          onClick={() => void fetchLeaderboard()}
        >
          ↻ Refresh Published Batch
        </button>
      </div>

      {/* 2. Opt-In 1-Strategy + 1-Agent Cohort Submission Panel */}
      <div className="panel lb-optin-panel">
        <div className="panel-header">
          <span>OPT-IN ARENA ENTRY (1 STRATEGY + 1 AGENT COHORT • 5-DAY IMMUTABLE SNAPSHOT)</span>
          {user && (
            <button
              type="button"
              className="zoom-fit-btn"
              onClick={() => setShowAuditHistory((v) => !v)}
            >
              {showAuditHistory ? "Hide Audit Ledger" : `Audit Ledger (${subHistory.length})`}
            </button>
          )}
        </div>

        {activeSub && (
          <div className="lb-active-slot">
            <div className="lb-active-slot-main">
              <span className="pill ok">ACTIVE SLOT LOCKED</span>
              <strong>
                {activeSub.strategyName} (v{activeSub.snapshot.versionNum})
              </strong>
              <code className="lb-hash-pill" title="Immutable SHA-256 snapshot digest">
                SHA256: {activeSub.snapshotHash.slice(0, 16)}…
              </code>
              <span className="lb-expiry-pill">
                ⏳ {formatRemainingWindow(activeSub.expiresAt)}
              </span>
            </div>
            <div className="lb-active-slot-sub">
              <span>
                Agent Cohort: {activeSub.snapshot.agentCount} agents • ₹
                {activeSub.snapshot.minCapitalRupees.toLocaleString()}–₹
                {activeSub.snapshot.maxCapitalRupees.toLocaleString()}
              </span>
              <button
                type="button"
                className="btn danger"
                disabled={withdrawing}
                onClick={() => void handleWithdraw()}
              >
                {withdrawing ? "Withdrawing..." : "Withdraw Entry"}
              </button>
            </div>
          </div>
        )}

        <div className="lb-optin-form">
          <div className="lb-form-field">
            <label>1. Strategy (Your Own Compiled Alpha)</label>
            <select
              value={selectedStratId}
              disabled={!user || submittableStrategies.length === 0 || submitting}
              onChange={(e) => setSelectedStratId(e.target.value)}
            >
              {submittableStrategies.length === 0 ? (
                <option value="">Write &amp; compile an alpha in Alpha Studio IDE first</option>
              ) : (
                submittableStrategies.map((s) => (
                  <option key={s.id} value={s.id}>
                    {s.name} (v{s.versions?.[0]?.versionNum ?? 1})
                  </option>
                ))
              )}
            </select>
          </div>

          <div className="lb-form-field">
            <label>2. Agent Cohort Size (1–100)</label>
            <input
              type="number"
              min={1}
              max={100}
              value={agentCount}
              disabled={!user || submitting}
              onChange={(e) => setAgentCount(Number(e.target.value))}
            />
          </div>

          <div className="lb-form-field">
            <label>Min Capital / Agent (₹)</label>
            <input
              type="number"
              min={10000}
              max={10000000}
              step={10000}
              value={minCap}
              disabled={!user || submitting}
              onChange={(e) => setMinCap(Number(e.target.value))}
            />
          </div>

          <div className="lb-form-field">
            <label>Max Capital / Agent (₹)</label>
            <input
              type="number"
              min={10000}
              max={10000000}
              step={10000}
              value={maxCap}
              disabled={!user || submitting}
              onChange={(e) => setMaxCap(Number(e.target.value))}
            />
          </div>

          <div className="lb-form-submit">
            <button
              type="button"
              className="btn primary"
              disabled={!user || !latestVersion || submitting}
              onClick={() => void handleFreezeAndSubmit()}
              title={
                cooldownHours > 0
                  ? `Freezes an immutable 5-day snapshot (${cooldownHours}h replacement cooldown)`
                  : "Freezes an immutable 5-day snapshot into the daily evaluation queue"
              }
            >
              {submitting
                ? "Freezing Snapshot..."
                : activeSub
                ? "🔒 Replace Active Snapshot"
                : "🔒 Freeze & Enter Arena"}
            </button>
          </div>
        </div>

        {/* Optional Parameter Range Locks for the Single Agent Cohort */}
        {latestVersion?.paramSchema && latestVersion.paramSchema.length > 0 && (
          <div className="lb-param-grid">
            {latestVersion.paramSchema.map((spec) => {
              const cur = paramRanges[spec.key] ?? {
                min: spec.defaultMin,
                max: spec.defaultMax,
              };
              return (
                <div key={spec.key} className="lb-param-card">
                  <span className="lb-param-label">
                    {spec.label} ({spec.unit})
                  </span>
                  <div className="lb-param-inputs">
                    <input
                      type="number"
                      step={spec.step}
                      min={spec.absMin}
                      max={spec.absMax}
                      value={cur.min}
                      onChange={(e) =>
                        setParamRanges((prev) => ({
                          ...prev,
                          [spec.key]: { ...cur, min: Number(e.target.value) },
                        }))
                      }
                    />
                    <span>to</span>
                    <input
                      type="number"
                      step={spec.step}
                      min={spec.absMin}
                      max={spec.absMax}
                      value={cur.max}
                      onChange={(e) =>
                        setParamRanges((prev) => ({
                          ...prev,
                          [spec.key]: { ...cur, max: Number(e.target.value) },
                        }))
                      }
                    />
                  </div>
                </div>
              );
            })}
          </div>
        )}

        {/* Append-Only Submission Audit History */}
        {showAuditHistory && subHistory.length > 0 && (
          <div className="lb-audit-drawer">
            <table className="data-table">
              <thead>
                <tr>
                  <th>Status</th>
                  <th>Strategy</th>
                  <th>Snapshot Hash</th>
                  <th>Submitted</th>
                  <th>Expires</th>
                </tr>
              </thead>
              <tbody>
                {subHistory.map((item) => (
                  <tr key={item.id}>
                    <td>
                      <span className={`pill ${item.status === "ACTIVE" ? "ok" : "idle"}`}>
                        {item.status}
                      </span>
                    </td>
                    <td>
                      {item.strategyName} (v{item.snapshot.versionNum})
                    </td>
                    <td>
                      <code>{item.snapshotHash.slice(0, 16)}…</code>
                    </td>
                    <td>{new Date(item.submittedAt).toLocaleString()}</td>
                    <td>{new Date(item.expiresAt).toLocaleString()}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {toast && (
        <div className={`studio-alert ${toast.kind === "err" ? "studio-alert--error" : "studio-alert--ok"}`}>
          {toast.text}
        </div>
      )}

      {/* 3. Published Global Rankings Table */}
      <div className="panel">
        <div className="panel-header">
          <span>
            PUBLISHED ARENA STANDINGS ({entries.length} ACTIVE ENTRANTS)
          </span>
          <div className="lb-sort-pills">
            {(
              [
                ["score", "Aegis Score"],
                ["sharpe", "Sharpe"],
                ["sortino", "Sortino"],
                ["return", "Return %"],
                ["drawdown", "Lowest DD"],
              ] as const
            ).map(([key, label]) => (
              <button
                key={key}
                type="button"
                className={`zoom-fit-btn ${sortBy === key ? "active" : ""}`}
                onClick={() => setSortBy(key)}
              >
                {label}
              </button>
            ))}
          </div>
        </div>

        {entries.length === 0 ? (
          <div className="empty-state" style={{ minHeight: 160 }}>
            No published leaderboard entries yet. Opt in above and run the daily evaluation worker to publish the first batch.
          </div>
        ) : (
          <table className="data-table lb-table">
            <thead>
              <tr>
                <th>Rank</th>
                <th>Alpha Strategy (Frozen Snapshot)</th>
                <th>Author</th>
                <th>Aegis Score</th>
                <th>Sharpe</th>
                <th>Sortino</th>
                <th>Return</th>
                <th>Max DD</th>
                <th>Fills</th>
                <th>Window</th>
                <th style={{ textAlign: "right" }}>Interact (Code Sealed)</th>
              </tr>
            </thead>
            <tbody>
              {entries.map((entry) => {
                const isExpanded = expandedEntryId === entry.entryId;
                return (
                  <Fragment key={entry.entryId}>
                    <tr
                      className={entry.isMine ? "lb-row-mine" : undefined}
                      onClick={() =>
                        setExpandedEntryId(isExpanded ? null : entry.entryId)
                      }
                      style={{ cursor: "pointer" }}
                    >
                      <td>
                        <span className={`rank-pill rank-${entry.rank <= 3 ? entry.rank : "n"}`}>
                          #{entry.rank}
                        </span>
                      </td>
                      <td>
                        <div className="lb-strat-cell">
                          <strong>{entry.strategyName}</strong>
                          <span className="lb-ver-tag">v{entry.versionNum}</span>
                          <code className="lb-hash-mini" title={entry.snapshotHash}>
                            #{entry.snapshotHash.slice(0, 8)}
                          </code>
                        </div>
                        {entry.description && (
                          <div className="lb-desc">{entry.description}</div>
                        )}
                      </td>
                      <td>@{entry.ownerUsername}</td>
                      <td>
                        <strong className={entry.aegisScore >= 0 ? "bid" : "ask"}>
                          {entry.aegisScore.toFixed(2)}
                        </strong>
                      </td>
                      <td>{entry.sharpeRatio.toFixed(2)}</td>
                      <td>{entry.sortinoRatio.toFixed(2)}</td>
                      <td className={entry.totalReturnPct >= 0 ? "bid" : "ask"}>
                        {entry.totalReturnPct >= 0 ? "+" : ""}
                        {entry.totalReturnPct.toFixed(2)}%
                      </td>
                      <td className="ask">-{entry.maxDrawdownPct.toFixed(2)}%</td>
                      <td>{entry.totalFills.toLocaleString()}</td>
                      <td>
                        <span className="lb-expiry-mini">
                          {formatRemainingWindow(entry.expiresAt)}
                        </span>
                      </td>
                      <td
                        style={{ textAlign: "right" }}
                        onClick={(e) => e.stopPropagation()}
                      >
                        <div className="lb-row-actions">
                          {entry.versionId && (
                            <button
                              type="button"
                              className="btn-tune-params"
                              title="Deploy this black-box opponent into your private Society Setup"
                              onClick={() => onDeployOpponent(entry)}
                            >
                              ⚔ Pit in Society
                            </button>
                          )}

                          {!entry.isMine && entry.isShareable && (
                            <button
                              type="button"
                              className="btn-edit-dsl"
                              disabled={
                                !user ||
                                entry.alreadyForkedByMe ||
                                forkingSubId === entry.submissionId
                              }
                              title="Fork frozen alpha into your catalog as a sealed black-box (code stays hidden)"
                              onClick={() => void handleForkSealed(entry)}
                            >
                              {entry.alreadyForkedByMe
                                ? "✓ Forked"
                                : forkingSubId === entry.submissionId
                                ? "Forking..."
                                : `⑂ Fork (${entry.forksCount})`}
                            </button>
                          )}
                        </div>
                      </td>
                    </tr>

                    {isExpanded && entry.regimeBreakdown?.length > 0 && (
                      <tr className="lb-regime-drawer">
                        <td colSpan={11}>
                          <div className="lb-regime-grid">
                            {entry.regimeBreakdown.map((reg) => (
                              <div key={reg.regimeName} className="lb-regime-card">
                                <div className="lb-regime-title">{reg.regimeName}</div>
                                <div className="lb-regime-stats">
                                  <span>
                                    Return:{" "}
                                    <strong className={reg.returnPct >= 0 ? "bid" : "ask"}>
                                      {reg.returnPct >= 0 ? "+" : ""}
                                      {reg.returnPct.toFixed(2)}%
                                    </strong>
                                  </span>
                                  <span>
                                    Sharpe: <strong>{reg.sharpeRatio.toFixed(2)}</strong>
                                  </span>
                                  <span>
                                    Sortino: <strong>{reg.sortinoRatio.toFixed(2)}</strong>
                                  </span>
                                  <span>
                                    Max DD:{" "}
                                    <strong className="ask">
                                      -{reg.maxDrawdownPct.toFixed(2)}%
                                    </strong>
                                  </span>
                                  <span>
                                    Fills: <strong>{reg.fills.toLocaleString()}</strong>
                                  </span>
                                </div>
                              </div>
                            ))}
                          </div>
                        </td>
                      </tr>
                    )}
                  </Fragment>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
    </section>
  );
}