import { useCallback, useEffect, useState } from "react";
import { useAuth } from "../context/AuthContext";
import type { CustomStrategyCatalogItem } from "../types/Strategy";

interface RegimeResult {
  regimeName: string;
  returnPct: number;
  sharpeRatio: number;
  maxDrawdownPct: number;
  fills: number;
}

export interface LeaderboardEntry {
  rank: number;
  entryId: string;
  strategyId: string;
  versionId: string;
  versionNum: number;
  strategyName: string;
  description: string;
  ownerId: string;
  ownerUsername: string;
  isShareable: boolean;
  isLiquidityProvider: boolean;
  isFork: boolean;
  forkedFromHandle?: string;
  forksCount: number;
  aegisScore: number;
  sharpeRatio: number;
  totalReturnPct: number;
  maxDrawdownPct: number;
  totalFills: number;
  winRatePct: number;
  benchmarkTicks: number;
  regimeBreakdown: RegimeResult[];
  evaluatedAt: string;
  isMine: boolean;
  alreadyForkedByMe: boolean;
}

interface BenchmarkJob {
  jobId: string;
  strategyId: string;
  versionId: string;
  strategyName: string;
  status: "QUEUED" | "RUNNING" | "COMPLETED" | "FAILED";
  progressPct: number;
  currentStage: string;
  error?: string;
  aegisScore?: number;
}

interface LeaderboardWorkspaceProps {
  myStrategies: CustomStrategyCatalogItem[];
  onRefreshCatalog: () => Promise<void> | void;
  onDeployOpponent: (entry: LeaderboardEntry) => void;
}

export function LeaderboardWorkspace({
  myStrategies,
  onRefreshCatalog,
  onDeployOpponent,
}: LeaderboardWorkspaceProps) {
  const { user } = useAuth();
  const [entries, setEntries] = useState<LeaderboardEntry[]>([]);
  const [jobs, setJobs] = useState<BenchmarkJob[]>([]);
  const [sortBy, setSortBy] = useState<"score" | "sharpe" | "return" | "drawdown">("score");
  const [selectedStratId, setSelectedStratId] = useState<string>("");
  const [submitting, setSubmitting] = useState(false);
  const [forkingId, setForkingId] = useState<string | null>(null);
  const [expandedEntryId, setExpandedEntryId] = useState<string | null>(null);
  const [toast, setToast] = useState<{ kind: "ok" | "err"; text: string } | null>(null);

  useEffect(() => {
    if (!selectedStratId && myStrategies.length > 0) {
      setSelectedStratId(myStrategies[0].id);
    }
  }, [myStrategies, selectedStratId]);

  const fetchLeaderboard = useCallback(async () => {
    try {
      const res = await fetch(`/api/leaderboard?sort=${sortBy}`, {
        credentials: "include",
      });
      if (!res.ok) return;
      const body = await res.json();
      setEntries(body.entries ?? []);
      setJobs(body.jobs ?? []);
    } catch {
      // Ignore transient network errors
    }
  }, [sortBy]);

  useEffect(() => {
    void fetchLeaderboard();
  }, [fetchLeaderboard]);

  const hasActiveJobs = jobs.some((j) => j.status === "QUEUED" || j.status === "RUNNING");

  useEffect(() => {
    if (!hasActiveJobs) return;
    const timer = window.setInterval(() => {
      void fetchLeaderboard();
    }, 1200);
    return () => window.clearInterval(timer);
  }, [hasActiveJobs, fetchLeaderboard]);

  const handleRunBenchmark = async () => {
    const strat = myStrategies.find((s) => s.id === selectedStratId);
    const latestVer = strat?.versions?.[0];
    if (!strat || !latestVer) return;

    setSubmitting(true);
    setToast(null);
    try {
      const res = await fetch("/api/leaderboard/benchmark", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({
          strategyId: strat.id,
          versionId: latestVer.id,
          strategyName: `${strat.name} (v${latestVer.versionNum})`,
        }),
      });
      if (!res.ok) {
        throw new Error((await res.text()) || "Benchmark submission failed");
      }
      setToast({
        kind: "ok",
        text: `Queued "${strat.name}" for asynchronous 3-Regime Total Market Benchmark (4,500 ticks).`,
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

  const handleForkSealed = async (entry: LeaderboardEntry) => {
    setForkingId(entry.strategyId);
    setToast(null);
    try {
      const res = await fetch("/api/strategies/fork", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({
          sourceStrategyId: entry.strategyId,
        }),
      });
      if (!res.ok) {
        throw new Error((await res.text()) || "Fork failed");
      }
      await Promise.all([onRefreshCatalog(), fetchLeaderboard()]);
      setToast({
        kind: "ok",
        text: `Forked "${entry.strategyName}" as a Sealed Black-Box Alpha. Deploy it in Society Setup (source code remains hidden).`,
      });
    } catch (err) {
      setToast({
        kind: "err",
        text: err instanceof Error ? err.message : String(err),
      });
    } finally {
      setForkingId(null);
    }
  };

  return (
    <section className="leaderboard-workspace">
      {/* Async Benchmark Submission Bar */}
      <div className="panel lb-submit-bar">
        <div className="lb-submit-info">
          <h3>TOTAL MARKET ALPHA BENCHMARK</h3>
          <p>
            Evaluates your strategy asynchronously across 3 canonical market regimes (Range, Breakout, Liquidity Shock • 4,500 ticks).
          </p>
        </div>

        <div className="lb-submit-controls">
          <select
            className="cohort-strategy-select"
            value={selectedStratId}
            disabled={!user || myStrategies.length === 0 || submitting}
            onChange={(e) => setSelectedStratId(e.target.value)}
          >
            {myStrategies.length === 0 ? (
              <option value="">No custom alphas compiled yet</option>
            ) : (
              myStrategies.map((s) => (
                <option key={s.id} value={s.id}>
                  {s.name} (v{s.versions?.[0]?.versionNum ?? 1})
                </option>
              ))
            )}
          </select>

          <button
            type="button"
            className="btn primary"
            disabled={!user || myStrategies.length === 0 || submitting}
            onClick={() => void handleRunBenchmark()}
          >
            {submitting ? "Queueing..." : "⚡ Run Async Benchmark"}
          </button>
        </div>
      </div>

      {/* Live Background Benchmark Job Progress */}
      {jobs.length > 0 && (
        <div className="lb-jobs-strip">
          {jobs.map((job) => (
            <div key={job.jobId} className={`lb-job-card lb-job-card--${job.status.toLowerCase()}`}>
              <div className="lb-job-top">
                <strong>{job.strategyName}</strong>
                <span className="lb-job-status">{job.status}</span>
              </div>
              <div className="lb-progress-track">
                <div className="lb-progress-fill" style={{ width: `${job.progressPct}%` }} />
              </div>
              <div className="lb-job-sub">
                {job.status === "FAILED"
                  ? job.error
                  : `${job.currentStage}${
                      job.status === "COMPLETED" && job.aegisScore !== undefined
                        ? ` • Score: ${job.aegisScore.toFixed(2)}`
                        : ""
                    }`}
              </div>
            </div>
          ))}
        </div>
      )}

      {toast && (
        <div className={`studio-alert ${toast.kind === "err" ? "studio-alert--error" : "studio-alert--ok"}`}>
          {toast.text}
        </div>
      )}

      {/* Ranked Global Alpha Table */}
      <div className="panel">
        <div className="panel-header">
          <span>GLOBAL QUANT LEADERBOARD ({entries.length} RANKED ALPHAS)</span>
          <div className="lb-sort-pills">
            {(
              [
                ["score", "Aegis Score"],
                ["sharpe", "Sharpe Ratio"],
                ["return", "Return %"],
                ["drawdown", "Lowest Drawdown"],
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
          <div className="empty-state" style={{ minHeight: 180 }}>
            No benchmarked strategies yet. Compile an AegisScript alpha and click "Run Async Benchmark" above.
          </div>
        ) : (
          <table className="data-table lb-table">
            <thead>
              <tr>
                <th>Rank</th>
                <th>Alpha Strategy</th>
                <th>Author</th>
                <th>Aegis Score</th>
                <th>Sharpe</th>
                <th>Return</th>
                <th>Max DD</th>
                <th>Fills</th>
                <th>Forks</th>
                <th style={{ textAlign: "right" }}>Interact (Code Sealed)</th>
              </tr>
            </thead>
            <tbody>
              {entries.map((entry) => {
                const isExpanded = expandedEntryId === entry.entryId;
                return (
                  <>
                    <tr
                      key={entry.entryId}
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
                          {entry.isFork && (
                            <span className="blackbox-pill" title="Code-sealed fork">
                              Sealed Fork
                            </span>
                          )}
                        </div>
                        {entry.description && (
                          <div className="lb-desc">{entry.description}</div>
                        )}
                      </td>
                      <td>
                        <span>@{entry.ownerUsername}</span>
                        {entry.forkedFromHandle && (
                          <div className="lb-desc">via @{entry.forkedFromHandle}</div>
                        )}
                      </td>
                      <td>
                        <strong className={entry.aegisScore >= 0 ? "bid" : "ask"}>
                          {entry.aegisScore.toFixed(2)}
                        </strong>
                      </td>
                      <td>{entry.sharpeRatio.toFixed(2)}</td>
                      <td className={entry.totalReturnPct >= 0 ? "bid" : "ask"}>
                        {entry.totalReturnPct >= 0 ? "+" : ""}
                        {entry.totalReturnPct.toFixed(2)}%
                      </td>
                      <td className="ask">-{entry.maxDrawdownPct.toFixed(2)}%</td>
                      <td>{entry.totalFills.toLocaleString()}</td>
                      <td>{entry.forksCount}</td>
                      <td
                        style={{ textAlign: "right" }}
                        onClick={(e) => e.stopPropagation()}
                      >
                        <div className="lb-row-actions">
                          <button
                            type="button"
                            className="btn-tune-params"
                            title="Add this black-box strategy into your Society Setup to trade against it"
                            onClick={() => onDeployOpponent(entry)}
                          >
                            ⚔ Pit in Society
                          </button>

                          {!entry.isMine && entry.isShareable && (
                            <button
                              type="button"
                              className="btn-edit-dsl"
                              disabled={!user || entry.alreadyForkedByMe || forkingId === entry.strategyId}
                              title="Clone into your catalog as a sealed black-box alpha (source code stays hidden)"
                              onClick={() => void handleForkSealed(entry)}
                            >
                              {entry.alreadyForkedByMe
                                ? "✓ Forked"
                                : forkingId === entry.strategyId
                                ? "Forking..."
                                : "⑂ Fork (Sealed)"}
                            </button>
                          )}
                        </div>
                      </td>
                    </tr>

                    {isExpanded && entry.regimeBreakdown?.length > 0 && (
                      <tr key={`${entry.entryId}-regimes`} className="lb-regime-drawer">
                        <td colSpan={10}>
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
                                  <span>Sharpe: <strong>{reg.sharpeRatio.toFixed(2)}</strong></span>
                                  <span>Max DD: <strong className="ask">-{reg.maxDrawdownPct.toFixed(2)}%</strong></span>
                                  <span>Fills: <strong>{reg.fills.toLocaleString()}</strong></span>
                                </div>
                              </div>
                            ))}
                          </div>
                        </td>
                      </tr>
                    )}
                  </>
                );
              })}
            </tbody>
          </table>
        )}
      </div>
    </section>
  );
}