import { useState } from "react";
import { AlphaStudio } from "./components/AlphaStudio";
import { ClashBookLanding } from "./components/ClashBookLanding";
import { CohortLedgerTable } from "./components/CohortLedgerTable";
import { ControlBar } from "./components/ControlBar";
import {
  LeaderboardWorkspace,
  type LeaderboardEntry,
} from "./components/LeaderBoardWorkspace";
import { MarketStateBar } from "./components/MarketStateBar";
import { PriceAndPnlChart } from "./components/PriceAndPnlChart";
import { StrategySocietyBuilder } from "./components/StrategySocietyBuilder";
import { TopBar } from "./components/TopBar";
import {
  VenueOrderBookCard,
  type VenueTelemetry,
} from "./components/VenueOrderBookCard";
import { useAuth } from "./context/AuthContext";
import { useAegisStream } from "./hooks/useAegisStream";
import { useSimConfig } from "./hooks/useSimConfig";
import "./App.css";

type WorkspaceTab = "overview" | "terminal" | "setup" | "ide" | "leaderboard";

const FALLBACK_VENUES: VenueTelemetry[] = [1, 2, 3].map((id) => ({
  venueId: id,
  active: true,
  stale: false,
  gapCount: 0,
  bestBid: 0,
  bestAsk: 0,
  bids: [],
  asks: [],
}));

export function App() {
  const { user, loading: authLoading } = useAuth();
  const [activeTab, setActiveTab] = useState<WorkspaceTab>("overview");
  const [editingStrategyId, setEditingStrategyId] = useState<string | undefined>();

  const {
    data,
    history,
    connected,
    startSimulation,
    stopSimulation,
    togglePause,
    toggleKillSwitch,
    toggleVenue,
  } = useAegisStream();

  const {
    cfg,
    catalog,
    refreshCatalog,
    updateConfig,
    addCohortGroup,
    selectCohortStrategy,
    updateCohort,
    updateCohortParam,
    removeCohort,
  } = useSimConfig();

  const isRunning = Boolean(data?.running);
  const isPaused = Boolean(data?.paused);
  const killSwitch = Boolean(data?.killSwitch);

  const totalAgents = cfg.cohorts.reduce((sum, c) => sum + (c.agentCount || 0), 0);

  const activeCohortNames =
    data?.cohorts && data.cohorts.length > 0
      ? data.cohorts.map((c: { name: string }) => c.name)
      : cfg.cohorts.map((c) => c.name);

  const venues: VenueTelemetry[] = data?.venues ?? FALLBACK_VENUES;

  const handleLaunch = () => {
    setActiveTab("terminal");
    if (!isRunning && connected) {
      void startSimulation(cfg);
    }
  };

  const handleDeployOpponent = (entry: LeaderboardEntry) => {
    addCohortGroup({
      name: `[Black-Box] ${entry.strategyName} (@${entry.ownerUsername})`,
      strategyType: "custom_dsl",
      customVersionId: entry.versionId,
      visibility: "blackbox",
      agentCount: 30,
      minCapitalRupees: 100_000,
      maxCapitalRupees: 300_000,
      params: {},
    });
    setActiveTab("setup");
  };

  return (
    <div className="terminal">
      <TopBar
        connected={connected}
        isRunning={isRunning}
        isPaused={isPaused}
        tick={data?.tick ?? 0}
        totalTicks={data?.totalTicks ?? cfg.totalTicks}
      />

      {!authLoading && !user && (
        <div className="auth-banner">
          <span>
            Sign in with Google in the top bar to save custom ClashScript alphas and test against hidden community bots.
          </span>
        </div>
      )}

      {/* Workspace Navigation & Quick Playback Bar */}
      <nav className="workspace-nav">
        <div className="nav-tabs" role="tablist">
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "overview"}
            className={`nav-tab ${activeTab === "overview" ? "active" : ""}`}
            onClick={() => setActiveTab("overview")}
          >
            Concept &amp; Benchmarks
          </button>

          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "terminal"}
            className={`nav-tab ${activeTab === "terminal" ? "active" : ""}`}
            onClick={() => setActiveTab("terminal")}
          >
            <span className={`nav-dot ${isRunning ? "live" : ""}`} />
            Live Market Terminal
          </button>

          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "setup"}
            className={`nav-tab ${activeTab === "setup" ? "active" : ""}`}
            onClick={() => setActiveTab("setup")}
          >
            Market &amp; Agents Setup
            <span className="nav-pill">
              {cfg.cohorts.length} cohorts • {totalAgents} agents
            </span>
          </button>

          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "ide"}
            className={`nav-tab nav-tab--ide ${activeTab === "ide" ? "active" : ""}`}
            disabled={!user}
            title={
              !user
                ? "Sign in with Google to open the ClashScript IDE"
                : "Write or edit custom ClashScript strategies"
            }
            onClick={() => {
              setEditingStrategyId(undefined);
              setActiveTab("ide");
            }}
          >
            {"</>"} Alpha Studio IDE
          </button>

          <button
            type="button"
            role="tab"
            aria-selected={activeTab === "leaderboard"}
            className={`nav-tab ${activeTab === "leaderboard" ? "active" : ""}`}
            onClick={() => setActiveTab("leaderboard")}
          >
            🏆 Alpha Leaderboard
          </button>
        </div>

        <div className="nav-quick-actions">
          {!isRunning ? (
            <button
              type="button"
              className="btn primary"
              disabled={!connected}
              onClick={handleLaunch}
            >
              ▶ Launch Simulation
            </button>
          ) : (
            <>
              <button
                type="button"
                className="btn warn"
                onClick={() => void togglePause(!isPaused)}
              >
                {isPaused ? "▶ Resume" : "❚❚ Pause"}
              </button>
              <button
                type="button"
                className="btn danger"
                onClick={() => void stopSimulation()}
              >
                ■ Stop
              </button>
            </>
          )}
        </div>
      </nav>

      {/* WORKSPACE 0: CONCEPT & MICROSTRUCTURE BENCHMARKS */}
      {activeTab === "overview" && (
        <ClashBookLanding
          connected={connected}
          isRunning={isRunning}
          tick={data?.tick ?? 0}
          totalTicks={data?.totalTicks ?? cfg.totalTicks}
          simConfig={cfg}
          history={history}
          onLaunchSimulator={handleLaunch}
          onRunConfigBenchmark={() => {
            if (!isRunning && connected) {
              void startSimulation({
                ...cfg,
                totalTicks: Math.max(cfg.totalTicks, 1000),
                tickIntervalMs: 1,
              });
            }
          }}
          onStopSimulation={() => void stopSimulation()}
          onOpenSetup={() => setActiveTab("setup")}
          onViewLeaderboard={() => setActiveTab("leaderboard")}
        />
      )}

      {/* WORKSPACE 1: LIVE MARKET TERMINAL */}
      {activeTab === "terminal" && (
        <>
          <MarketStateBar
            marketState={data?.marketState}
            defaultP0Rupees={data?.referenceP0 ?? cfg.p0Rupees}
          />

          <main className="workspace">
            <PriceAndPnlChart
              history={history}
              referenceP0={data?.referenceP0 ?? cfg.p0Rupees}
              cohortNames={activeCohortNames}
            />

            <div className="venues-grid">
              {venues.map((venue) => (
                <VenueOrderBookCard
                  key={venue.venueId}
                  venue={venue}
                  onToggleVenue={(venueId, active) => void toggleVenue(venueId, active)}
                />
              ))}
            </div>

            <CohortLedgerTable
  cohorts={data?.cohorts ?? []}
  totalFeesCollectedRupees={data?.totalFeesCollectedRupees}
  makerFeeBps={data?.makerFeeBps}
  takerFeeBps={data?.takerFeeBps}
/>
          </main>
        </>
      )}

      {/* WORKSPACE 2: MARKET & AGENTS SETUP */}
      {activeTab === "setup" && (
        <div className="setup-workspace">
          <ControlBar
            cfg={cfg}
            isRunning={isRunning}
            isPaused={isPaused}
            killSwitch={killSwitch}
            connected={connected}
            onUpdateConfig={updateConfig}
            onLaunch={handleLaunch}
            onTogglePause={() => void togglePause(!isPaused)}
            onStop={() => void stopSimulation()}
            onToggleKillSwitch={() => void toggleKillSwitch(!killSwitch)}
          />

          <StrategySocietyBuilder
            cohorts={cfg.cohorts}
            catalog={catalog}
            isRunning={isRunning}
            onOpenAlphaStudio={(stratId) => {
              setEditingStrategyId(stratId);
              setActiveTab("ide");
            }}
            onAddCohort={() => addCohortGroup()}
            onSelectStrategy={selectCohortStrategy}
            onUpdateCohort={updateCohort}
            onUpdateCohortParam={updateCohortParam}
            onRemoveCohort={removeCohort}
          />
        </div>
      )}

      {/* WORKSPACE 3: INLINE ALPHA STUDIO IDE */}
      {activeTab === "ide" && (
        <AlphaStudio
          inline
          existingStrategies={catalog.mine}
          editingStrategyId={editingStrategyId}
          onClose={() => setActiveTab("setup")}
          onSaved={(saved, addToSociety) => {
            void refreshCatalog();
            if (addToSociety && saved.versionId) {
              const params: Record<string, { min: number; max: number }> = {};
              for (const p of saved.schema) {
                params[p.key] = { min: p.defaultMin, max: p.defaultMax };
              }
              addCohortGroup({
                name: `${saved.name} (Custom)`,
                strategyType: "custom_dsl",
                customVersionId: saved.versionId,
                visibility: "own",
                agentCount: 30,
                minCapitalRupees: 100_000,
                maxCapitalRupees: 300_000,
                params,
              });
              setActiveTab("setup");
            }
          }}
        />
      )}

      {/* WORKSPACE 4: ALPHA LEADERBOARD */}
      {activeTab === "leaderboard" && (
        <LeaderboardWorkspace
          myStrategies={catalog.mine}
          onRefreshCatalog={refreshCatalog}
          onDeployOpponent={handleDeployOpponent}
        />
      )}
    </div>
  );
}

export default App;