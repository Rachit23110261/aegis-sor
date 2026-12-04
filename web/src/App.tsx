import { CohortLedgerTable } from "./components/CohortLedgerTable";
import { ControlBar } from "./components/ControlBar";
import { PriceAndPnlChart } from "./components/PriceAndPnlChart";
import { StrategySocietyBuilder } from "./components/StrategySocietyBuilder";
import { TelemetryKpiStrip } from "./components/TelemetryKpiStrip";
import { TopBar } from "./components/TopBar";
import {
  VenueOrderBookCard,
  type VenueTelemetry,
} from "./components/VenueOrderBookCard";
import { useAegisStream } from "./hooks/useAegisStream";
import { useSimConfig } from "./hooks/useSimConfig";
import "./App.css";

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
    strategies,
    updateConfig,
    addCohortGroup,
    updateCohort,
    updateCohortParam,
    removeCohort,
  } = useSimConfig();

  const isRunning = Boolean(data?.running);
  const isPaused = Boolean(data?.paused);
  const killSwitch = Boolean(data?.killSwitch);

  const activeCohortNames =
    data?.cohorts && data.cohorts.length > 0
      ? data.cohorts.map((c) => c.name)
      : cfg.cohorts.map((c) => c.name);

  const venues = data?.venues ?? FALLBACK_VENUES;

  return (
    <div className="terminal">
      <TopBar
        connected={connected}
        isRunning={isRunning}
        isPaused={isPaused}
        tick={data?.tick ?? 0}
        totalTicks={data?.totalTicks ?? cfg.totalTicks}
      />

      <ControlBar
        cfg={cfg}
        isRunning={isRunning}
        isPaused={isPaused}
        killSwitch={killSwitch}
        connected={connected}
        onUpdateConfig={updateConfig}
        onLaunch={() => void startSimulation(cfg)}
        onTogglePause={() => void togglePause(!isPaused)}
        onStop={() => void stopSimulation()}
        onToggleKillSwitch={() => void toggleKillSwitch(!killSwitch)}
      />

      <StrategySocietyBuilder
        cohorts={cfg.cohorts}
        strategies={strategies}
        isRunning={isRunning}
        onAddCohort={addCohortGroup}
        onUpdateCohort={updateCohort}
        onUpdateCohortParam={updateCohortParam}
        onRemoveCohort={removeCohort}
      />

      <TelemetryKpiStrip data={data} fallbackP0={cfg.p0Rupees} />

      <main className="workspace">
        <div className="left-col">
          <PriceAndPnlChart
            history={history}
            referenceP0={data?.referenceP0 ?? cfg.p0Rupees}
            cohortNames={activeCohortNames}
          />
          <CohortLedgerTable cohorts={data?.cohorts ?? []} />
        </div>

        <div className="venues-grid">
          {venues.map((venue) => (
            <VenueOrderBookCard
              key={venue.venueId}
              venue={venue}
              onToggleVenue={(venueId, active) => void toggleVenue(venueId, active)}
            />
          ))}
        </div>
      </main>
    </div>
  );
}

export default App;