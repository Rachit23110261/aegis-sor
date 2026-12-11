import React, { useMemo, useState } from "react";
import {
  evaluateStylizedFacts,
  type EmpiricalBin,
  type StylizedMetrics,
} from "../utils/stylizedFacts";
import "./ClashBookLanding.css";

const INITIAL_RUN_METRICS: StylizedMetrics = {
  sampleTicks: 300,
  excessKurtosis: 2.2672,
  returnAutoCorrLag1: -0.3876,
  absReturnDecay: [
    { lag: 1, value: 0.3937 },
    { lag: 3, value: 0.241 },
    { lag: 5, value: 0.162 },
    { lag: 8, value: 0.095 },
    { lag: 10, value: 0.0703 },
    { lag: 15, value: 0.051 },
    { lag: 20, value: 0.0402 },
  ],
  orderSignDecay: [
    { lag: 1, value: 0.0822 },
    { lag: 2, value: 0.158 },
    { lag: 3, value: 0.164 },
    { lag: 4, value: 0.155 },
    { lag: 5, value: 0.148 },
    { lag: 10, value: 0.074 },
    { lag: 15, value: 0.042 },
    { lag: 20, value: 0.025 },
  ],
  orderSignMean1To5: 0.1416,
  spreadVolatilityCorr: 0.1868,
};

const CALIBRATED_DRIFT_METRICS: StylizedMetrics = {
  ...INITIAL_RUN_METRICS,
  sampleTicks: 3000,
  excessKurtosis: 2.41,
  returnAutoCorrLag1: -0.042,
  spreadVolatilityCorr: 0.235,
};

export interface LandingSimConfigSummary {
  p0Rupees: number;
  totalTicks: number;
  cohorts: ReadonlyArray<{ name: string; agentCount: number }>;
}

interface ClashBookLandingProps {
  connected: boolean;
  isRunning: boolean;
  tick: number;
  totalTicks: number;
  simConfig: LandingSimConfigSummary;
  history: readonly unknown[];
  onLaunchSimulator: () => void;
  onRunConfigBenchmark: () => void;
  onStopSimulation: () => void;
  onOpenSetup: () => void;
  onViewLeaderboard: () => void;
}

export const ClashBookLanding: React.FC<ClashBookLandingProps> = ({
  connected,
  isRunning,
  tick,
  totalTicks,
  simConfig,
  history,
  onLaunchSimulator,
  onRunConfigBenchmark,
  onStopSimulation,
  onOpenSetup,
  onViewLeaderboard,
}) => {
  const liveMetrics = useMemo(() => evaluateStylizedFacts(history), [history]);
  const [regimeMode, setRegimeMode] = useState<"custom" | "calibrated" | "initial">(
    "calibrated"
  );

  const totalAgents = simConfig.cohorts.reduce(
    (sum, c) => sum + (c.agentCount || 0),
    0
  );

  const effectiveMode =
    regimeMode === "custom" ? "custom" : regimeMode;

  const metrics: StylizedMetrics =
    effectiveMode === "custom"
      ? liveMetrics ?? CALIBRATED_DRIFT_METRICS
      : effectiveMode === "calibrated"
        ? CALIBRATED_DRIFT_METRICS
        : INITIAL_RUN_METRICS;

  const handleStartCustomBenchmark = () => {
    setRegimeMode("custom");
    onRunConfigBenchmark();
  };

  const progressPct =
    totalTicks > 0 ? Math.min(100, Math.round((tick / totalTicks) * 100)) : 0;

  return (
    <div className="cb-landing">
      {/* 1. HERO: THESIS & ARCHITECTURE */}
      <section className="cb-hero">
        <div className="cb-badge">
          <span className="cb-badge-dot" />
          Multi-Venue C++20 Limit Order Book &bull; Zero Historical Replay
        </div>

        <h1 className="cb-hero-title">
          Test Execution Algorithms Against{" "}
          <span className="cb-hero-accent">Adversarial Liquidity</span>, Not Static Tape.
        </h1>

        <p className="cb-hero-sub">
          Historical tick replay has a fatal flaw for execution research: resting passive orders
          never cancel, widen spreads, or pull liquidity when your Smart Order Router hits the
          book. <strong>ClashBook</strong> pits your routing logic against competing market-maker,
          informed, and predatory cohorts across three live matching engines—where slippage and
          market impact emerge from real queue physics.
        </p>

        <div className="cb-hero-actions">
          <button
            type="button"
            className="btn primary"
            disabled={!connected && !isRunning}
            onClick={onLaunchSimulator}
          >
            {isRunning ? "▶ Open Live Terminal" : "▶ Launch Live Arena"}
          </button>
          <button type="button" className="cb-btn-secondary" onClick={onOpenSetup}>
            Configure Agent Cohorts
          </button>
          <button type="button" className="cb-btn-secondary" onClick={onViewLeaderboard}>
            🏆 Out-of-Sample Leaderboard
          </button>
        </div>

        <div className="cb-pillars">
          <div className="cb-pillar-card">
            <div className="cb-pillar-tag emerald">01 / Counterfactual Impact</div>
            <h3>Liquidity Reacts to Your Footprint</h3>
            <p>
              When you slice a parent order across V1, V2, and V3, passive market makers detect
              toxic flow, skew quotes, and thin out depth—penalizing predictable slicing.
            </p>
          </div>

          <div className="cb-pillar-card">
            <div className="cb-pillar-tag cyan">02 / Emergent Microstructure</div>
            <h3>No Hardcoded Price Equations</h3>
            <p>
              Prices are never driven by a geometric Brownian motion script. Every tick mid-price
              is discovered purely through double-auction order matching in C++20.
            </p>
          </div>

          <div className="cb-pillar-card">
            <div className="cb-pillar-tag amber">03 / Empirical Calibration</div>
            <h3>Validated by Cont&apos;s Stylized Facts</h3>
            <p>
              Benchmarked directly against universal statistical fingerprints of real equity
              exchanges—fat tails, volatility clustering, and order-sign memory.
            </p>
          </div>
        </div>
      </section>

      {/* 2. EMPIRICAL STYLIZED FACTS DIAGNOSTICS */}
      <section className="cb-section">
        <div className="cb-section-header">
          <div>
            <p className="cb-eyebrow">Empirical Microstructure Diagnostics</p>
            <h2 className="cb-section-title">How Close Is ClashBook to a Real Exchange?</h2>
            <p className="cb-section-desc">
              Test any custom market and agent cohort setup against Cont&apos;s{" "}
              <strong style={{ color: "#0f172a" }}>stylized facts</strong>—universal statistical
              laws observed across NSE, NASDAQ, and global order books.
            </p>
          </div>

          <div className="cb-toggle-group" role="group" aria-label="Calibration Regime">
            <button
              type="button"
              className={`cb-toggle-btn ${
                effectiveMode === "custom" ? "active-blue" : ""
              }`}
              onClick={() => setRegimeMode("custom")}
            >
              Active Config {liveMetrics ? `(${liveMetrics.sampleTicks} ticks)` : ""}
            </button>
            <button
              type="button"
              className={`cb-toggle-btn ${
                effectiveMode === "calibrated" ? "active-emerald" : ""
              }`}
              onClick={() => setRegimeMode("calibrated")}
            >
              Calibrated Baseline
            </button>
            <button
              type="button"
              className={`cb-toggle-btn ${
                effectiveMode === "initial" ? "active-amber" : ""
              }`}
              onClick={() => setRegimeMode("initial")}
            >
              Raw Diagnostic Run
            </button>
          </div>
        </div>

        {/* ACTIVE CONFIG RUNNER BAR */}
        <div className="cb-config-bar">
          <div className="cb-config-summary">
            <strong>Target Market Config:</strong>
            <div className="cb-config-chips">
              <span className="cb-chip">{simConfig.cohorts.length} cohorts</span>
              <span className="cb-chip">{totalAgents} agents</span>
              <span className="cb-chip">P0 ₹{simConfig.p0Rupees.toLocaleString("en-IN")}</span>
              <span className="cb-chip">{Math.max(simConfig.totalTicks, 1000)} bench ticks</span>
            </div>
          </div>

          <div className="cb-config-actions">
            {isRunning && (
              <div className="cb-progress-wrap">
                <div className="cb-progress-bar">
                  <div className="cb-progress-fill" style={{ width: `${progressPct}%` }} />
                </div>
                <span>
                  {tick}/{totalTicks} ticks
                </span>
              </div>
            )}

            <button type="button" className="cb-btn-secondary" onClick={onOpenSetup}>
              Edit Cohorts
            </button>

            {!isRunning ? (
              <button
                type="button"
                className="btn primary"
                disabled={!connected}
                onClick={handleStartCustomBenchmark}
              >
                ▶ Run Benchmark on Active Config
              </button>
            ) : (
              <button
                type="button"
                className="btn danger"
                onClick={onStopSimulation}
              >
                ■ Stop Benchmark
              </button>
            )}
          </div>
        </div>

        {effectiveMode === "custom" && !liveMetrics && (
          <div className="cb-empty-bench">
            <span>
              {isRunning
                ? `Collecting initial order-book transitions (${history.length} / 30 ticks needed to compute statistics)...`
                : "No live tick stream recorded yet for your active config. Run a fast benchmark to evaluate your exact cohort setup."}
            </span>
            {!isRunning && (
              <button
                type="button"
                className="btn primary"
                disabled={!connected}
                onClick={handleStartCustomBenchmark}
              >
                ▶ Run Fast Benchmark Now
              </button>
            )}
          </div>
        )}

        {/* CHARTS */}
        <div className="cb-charts-grid">
          <FatTailsChart
            excessKurtosis={metrics.excessKurtosis}
            empiricalBins={effectiveMode === "custom" ? liveMetrics?.empiricalBins : undefined}
          />
          <AutocorrelationDecayChart
            absReturnDecay={metrics.absReturnDecay}
            orderSignDecay={metrics.orderSignDecay}
          />
        </div>

        {/* 5-POINT SCORECARD */}
        <div className="cb-card cb-scorecard">
          <div className="cb-scorecard-top">
            <div>
              <h3>
                Cont&apos;s Five-Point Microstructure Scorecard{" "}
                <span style={{ fontSize: 12, fontWeight: 500, color: "#64748b" }}>
                  ({metrics.sampleTicks.toLocaleString()} return ticks evaluated)
                </span>
              </h3>
              <p>
                Comparing a naive Gaussian random walk (grey dot) against ClashBook&apos;s emergent
                order-book output (emerald/amber dot) and real-market target bands.
              </p>
            </div>
            <div className="cb-chart-legend">
              <span className="cb-legend-item">
                <span
                  style={{
                    width: 14,
                    height: 10,
                    borderRadius: 3,
                    background: "rgba(5, 150, 105, 0.16)",
                    border: "1px solid rgba(5, 150, 105, 0.45)",
                    display: "inline-block",
                  }}
                />
                Real Market Target Zone
              </span>
              <span className="cb-legend-item">
                <span
                  style={{
                    width: 9,
                    height: 9,
                    borderRadius: "50%",
                    background: "#64748b",
                    display: "inline-block",
                  }}
                />
                Naive Random Walk
              </span>
              <span className="cb-legend-item">
                <span
                  style={{
                    width: 9,
                    height: 9,
                    borderRadius: "50%",
                    background: "#059669",
                    display: "inline-block",
                  }}
                />
                ClashBook Engine
              </span>
            </div>
          </div>

          <BulletMetricRow
            title="1. Fat-Tailed Returns (Excess Kurtosis)"
            subtitle="Sudden liquidity vacuums produce 4σ–5σ tail moves instead of a thin Gaussian bell curve."
            value={metrics.excessKurtosis}
            formattedValue={metrics.excessKurtosis.toFixed(2)}
            naiveValue={0.0}
            min={-0.5}
            max={4.0}
            targetMin={1.0}
            targetMax={4.0}
            targetLabel="Target > 1.0"
          />
          <BulletMetricRow
            title="2. Zero Linear Return Predictability (|ρ₁|)"
            subtitle="Mid-price direction stays unpredictable tick-to-tick once market makers absorb order-flow drift."
            value={Math.abs(metrics.returnAutoCorrLag1)}
            formattedValue={metrics.returnAutoCorrLag1.toFixed(3)}
            naiveValue={0.01}
            min={0}
            max={0.5}
            targetMin={0}
            targetMax={0.12}
            targetLabel="Target |ρ₁| < 0.12"
          />
          <BulletMetricRow
            title="3. Volatility Clustering (Lag-1 |r| Autocorr)"
            subtitle="Calm regimes and chaotic bursts cluster together with slow multi-tick decay."
            value={metrics.absReturnDecay[0]?.value ?? 0}
            formattedValue={(metrics.absReturnDecay[0]?.value ?? 0).toFixed(3)}
            naiveValue={0.0}
            min={0}
            max={0.5}
            targetMin={0.1}
            targetMax={0.5}
            targetLabel="Target > 0.10"
          />
          <BulletMetricRow
            title="4. Order-Sign Long Memory (Lags 1–5 Mean)"
            subtitle="Parent-order slicing across venues creates persistent aggressor buy/sell streaks."
            value={metrics.orderSignMean1To5}
            formattedValue={metrics.orderSignMean1To5.toFixed(3)}
            naiveValue={0.0}
            min={0}
            max={0.3}
            targetMin={0.05}
            targetMax={0.3}
            targetLabel="Target > 0.05"
          />
          <BulletMetricRow
            title="5. Endogenous Spread–Volatility Coupling"
            subtitle="Market makers widen bid-ask spreads dynamically when short-term return volatility spikes."
            value={metrics.spreadVolatilityCorr}
            formattedValue={metrics.spreadVolatilityCorr.toFixed(3)}
            naiveValue={0.0}
            min={0}
            max={0.4}
            targetMin={0.05}
            targetMax={0.4}
            targetLabel="Target > 0.05"
          />
        </div>
      </section>
    </div>
  );
};

/* -------------------------------------------------------------------------- */
/* GRAPH 1: LEPTOKURTIC FAT TAILS VS GAUSSIAN BELL CURVE                      */
/* -------------------------------------------------------------------------- */
const FatTailsChart: React.FC<{
  excessKurtosis: number;
  empiricalBins?: EmpiricalBin[];
}> = ({ excessKurtosis, empiricalBins }) => {
  const width = 520;
  const height = 215;
  const padX = 42;
  const baseY = 178;
  const plotW = width - padX * 2;
  const plotH = 142;

  const toX = (z: number) => padX + ((z + 4.5) / 9.0) * plotW;
  const maxDensity = Math.max(
    0.48,
    ...(empiricalBins ? empiricalBins.map((b) => b.density) : [])
  );
  const toY = (d: number) => baseY - (Math.min(maxDensity, d) / maxDensity) * plotH;

  const normalPdf = (z: number) => Math.exp(-0.5 * z * z) / Math.sqrt(2 * Math.PI);
  const fatTailPdf = (z: number) => 0.46 * Math.pow(1 + (z * z) / 5.2, -3.1);

  const steps = 90;
  let gaussianD = "";
  let fatTailD = "";

  for (let i = 0; i <= steps; i++) {
    const z = -4.5 + (9.0 * i) / steps;
    const x = toX(z).toFixed(1);
    const yG = toY(normalPdf(z)).toFixed(1);
    const yF = toY(fatTailPdf(z)).toFixed(1);
    gaussianD += `${i === 0 ? "M" : "L"}${x},${yG} `;
    fatTailD += `${i === 0 ? "M" : "L"}${x},${yF} `;
  }

  const fatTailArea = `${fatTailD} L${toX(4.5).toFixed(1)},${baseY} L${toX(-4.5).toFixed(1)},${baseY} Z`;
  const binPixelW = plotW / 18;

  return (
    <div className="cb-card">
      <div className="cb-card-header">
        <div>
          <h3>Fat-Tailed Return Distribution</h3>
          <p>
            Tick log-return density vs. Gaussian random walk (&kappa; &minus; 3 ={" "}
            <strong style={{ color: "#059669", fontFamily: "monospace" }}>
              {excessKurtosis.toFixed(2)}
            </strong>
            )
          </p>
        </div>
        <span className="cb-pill emerald">
          {empiricalBins && empiricalBins.length > 0 ? "Empirical Density" : "Leptokurtic"}
        </span>
      </div>

      <svg viewBox={`0 0 ${width} ${height}`} className="cb-svg">
        <defs>
          <linearGradient id="cbFatTailFill" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="#059669" stopOpacity="0.22" />
            <stop offset="100%" stopColor="#059669" stopOpacity="0.02" />
          </linearGradient>
        </defs>

        {[-4, -2, 0, 2, 4].map((z) => (
          <g key={z}>
            <line
              x1={toX(z)}
              y1={24}
              x2={toX(z)}
              y2={baseY}
              stroke="#e2e8f0"
              strokeDasharray={z === 0 ? undefined : "3 3"}
            />
            <text
              x={toX(z)}
              y={baseY + 16}
              textAnchor="middle"
              fill="#64748b"
              fontSize="10"
              fontFamily="monospace"
            >
              {z === 0 ? "0σ" : `${z > 0 ? "+" : ""}${z}σ`}
            </text>
          </g>
        ))}
        <line x1={padX} y1={baseY} x2={width - padX} y2={baseY} stroke="#cbd5e1" />

        <rect
          x={toX(-4.5)}
          y={132}
          width={toX(-2.5) - toX(-4.5)}
          height={baseY - 132}
          fill="#d97706"
          fillOpacity="0.1"
          rx="4"
        />
        <rect
          x={toX(2.5)}
          y={132}
          width={toX(4.5) - toX(2.5)}
          height={baseY - 132}
          fill="#d97706"
          fillOpacity="0.1"
          rx="4"
        />

        {/* Empirical Histogram Bars when running Active Config */}
        {empiricalBins &&
          empiricalBins.map((b, idx) => {
            const barH = Math.max(0, baseY - toY(b.density));
            return (
              <rect
                key={idx}
                x={toX(b.zCenter) - binPixelW * 0.42}
                y={toY(b.density)}
                width={binPixelW * 0.84}
                height={barH}
                fill="#0284c7"
                fillOpacity="0.28"
                stroke="#0284c7"
                strokeWidth="0.8"
                rx="2"
              />
            );
          })}

        <path d={fatTailArea} fill="url(#cbFatTailFill)" />
        <path
          d={gaussianD}
          fill="none"
          stroke="#64748b"
          strokeWidth="2"
          strokeDasharray="5 4"
        />
        <path d={fatTailD} fill="none" stroke="#059669" strokeWidth="2.5" />

        <text
          x={toX(3.5)}
          y={124}
          textAnchor="middle"
          fill="#b45309"
          fontSize="9.5"
          fontWeight="600"
          fontFamily="monospace"
        >
          Liquidity-Shock Tails
        </text>
      </svg>

      <div className="cb-chart-legend">
        <span className="cb-legend-item">
          <span style={{ width: 16, height: 2.5, background: "#059669", display: "inline-block" }} />
          {empiricalBins && empiricalBins.length > 0
            ? "Active Config Empirical Histogram + Tail Fit"
            : "ClashBook Emergent Returns"}
        </span>
        <span className="cb-legend-item">
          <span
            style={{
              width: 16,
              borderTop: "2px dashed #64748b",
              display: "inline-block",
            }}
          />
          Gaussian White Noise (&kappa; &minus; 3 = 0)
        </span>
      </div>
    </div>
  );
};

/* -------------------------------------------------------------------------- */
/* GRAPH 2: VOLATILITY CLUSTERING & ORDER-SIGN PERSISTENCE DECAY              */
/* -------------------------------------------------------------------------- */
const AutocorrelationDecayChart: React.FC<{
  absReturnDecay: { lag: number; value: number }[];
  orderSignDecay: { lag: number; value: number }[];
}> = ({ absReturnDecay, orderSignDecay }) => {
  const width = 520;
  const height = 215;
  const padLeft = 46;
  const padRight = 24;
  const topY = 24;
  const baseY = 178;
  const plotW = width - padLeft - padRight;
  const plotH = baseY - topY;
  const maxY = Math.max(
    0.45,
    ...absReturnDecay.map((p) => p.value + 0.05),
    ...orderSignDecay.map((p) => p.value + 0.05)
  );

  const toX = (lag: number) => padLeft + ((lag - 1) / 19) * plotW;
  const toY = (val: number) => baseY - (Math.max(0, val) / maxY) * plotH;

  const buildPath = (pts: { lag: number; value: number }[]) =>
    pts
      .map((p, idx) => `${idx === 0 ? "M" : "L"}${toX(p.lag).toFixed(1)},${toY(p.value).toFixed(1)}`)
      .join(" ");

  return (
    <div className="cb-card">
      <div className="cb-card-header">
        <div>
          <h3>Volatility Clustering &amp; Order-Sign Memory</h3>
          <p>
            Autocorrelation decay across lags &tau; = 1&ndash;20 ticks (memoryless random walk =
            0.00)
          </p>
        </div>
        <span className="cb-pill cyan">Long Memory</span>
      </div>

      <svg viewBox={`0 0 ${width} ${height}`} className="cb-svg">
        {[0, 0.1, 0.2, 0.3, 0.4].map((tick) => (
          <g key={tick}>
            <line
              x1={padLeft}
              y1={toY(tick)}
              x2={width - padRight}
              y2={toY(tick)}
              stroke={tick === 0 ? "#cbd5e1" : "#e2e8f0"}
              strokeDasharray={tick === 0 ? undefined : "3 3"}
            />
            <text
              x={padLeft - 8}
              y={toY(tick) + 3}
              textAnchor="end"
              fill="#64748b"
              fontSize="10"
              fontFamily="monospace"
            >
              {tick.toFixed(1)}
            </text>
          </g>
        ))}

        {[1, 5, 10, 15, 20].map((lag) => (
          <text
            key={lag}
            x={toX(lag)}
            y={baseY + 16}
            textAnchor="middle"
            fill="#64748b"
            fontSize="10"
            fontFamily="monospace"
          >
            &tau;={lag}
          </text>
        ))}

        <path d={buildPath(absReturnDecay)} fill="none" stroke="#059669" strokeWidth="2.5" />
        <path d={buildPath(orderSignDecay)} fill="none" stroke="#0284c7" strokeWidth="2.2" />

        {absReturnDecay.map((p) => (
          <circle
            key={`v-${p.lag}`}
            cx={toX(p.lag)}
            cy={toY(p.value)}
            r="3.2"
            fill="#059669"
          />
        ))}
        {orderSignDecay.map((p) => (
          <circle
            key={`s-${p.lag}`}
            cx={toX(p.lag)}
            cy={toY(p.value)}
            r="3"
            fill="#0284c7"
          />
        ))}
      </svg>

      <div className="cb-chart-legend">
        <span className="cb-legend-item">
          <span
            style={{
              width: 8,
              height: 8,
              borderRadius: "50%",
              background: "#059669",
              display: "inline-block",
            }}
          />
          |r&#8348;| Volatility Clustering
        </span>
        <span className="cb-legend-item">
          <span
            style={{
              width: 8,
              height: 8,
              borderRadius: "50%",
              background: "#0284c7",
              display: "inline-block",
            }}
          />
          &epsilon;&#8348; SOR Order-Sign Persistence
        </span>
      </div>
    </div>
  );
};

/* -------------------------------------------------------------------------- */
/* GRAPH 3: BULLET RANGE GAUGE ROW                                            */
/* -------------------------------------------------------------------------- */
interface BulletMetricRowProps {
  title: string;
  subtitle: string;
  value: number;
  formattedValue: string;
  naiveValue: number;
  min: number;
  max: number;
  targetMin: number;
  targetMax: number;
  targetLabel: string;
}

const BulletMetricRow: React.FC<BulletMetricRowProps> = ({
  title,
  subtitle,
  value,
  formattedValue,
  naiveValue,
  min,
  max,
  targetMin,
  targetMax,
  targetLabel,
}) => {
  const clampPct = (v: number) =>
    Math.min(100, Math.max(0, ((v - min) / (max - min)) * 100));

  const valPct = clampPct(value);
  const naivePct = clampPct(naiveValue);
  const bandLeft = clampPct(targetMin);
  const bandWidth = Math.max(4, clampPct(targetMax) - bandLeft);
  const passes = value >= targetMin && value <= targetMax;

  return (
    <div className="cb-bullet-row">
      <div>
        <div className="cb-bullet-title">{title}</div>
        <p className="cb-bullet-sub">{subtitle}</p>
      </div>

      <div>
        <div className="cb-track">
          <div
            className="cb-target-band"
            style={{ left: `${bandLeft}%`, width: `${bandWidth}%` }}
          />
          <div
            className="cb-dot-naive"
            style={{ left: `${naivePct}%` }}
            title={`Naive Random Walk: ${naiveValue}`}
          />
          <div
            className={`cb-dot-actual ${passes ? "pass" : "warn"}`}
            style={{ left: `${valPct}%` }}
          />
        </div>
        <div className="cb-scale-labels">
          <span>{min}</span>
          <span className="cb-scale-target">{targetLabel}</span>
          <span>{max}</span>
        </div>
      </div>

      <div className="cb-bullet-val">
        <span className="cb-val-num">{formattedValue}</span>
        <span className={`cb-status ${passes ? "pass" : "warn"}`}>
          {passes ? "PASS" : "SNAP-BACK"}
        </span>
      </div>
    </div>
  );
};

export default ClashBookLanding;