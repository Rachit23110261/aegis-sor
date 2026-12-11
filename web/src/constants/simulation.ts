import type {
  ParamRange,
  SimConfig,
  StrategyDescriptor,
} from "../types/telemetry";

export const VENUE_NAMES: Record<number, string> = {
  1: "NSE-SIM",
  2: "BSE-SIM",
  3: "MSE-SIM",
};

export const CAPITAL_PRESETS = [
  { label: "1.6K–16K", min: 1600, max: 16000 },
  { label: "20K–30K", min: 20000, max: 30000 },
  { label: "16L–20L", min: 1600000, max: 2000000 },
] as const;

export const DEFAULT_STRATEGIES: StrategyDescriptor[] = [
  {
    type: "mean_reversion",
    label: "Mean Reversion",
    params: [
      { key: "lookback", label: "Lookback", unit: "ticks", kind: "int", step: 1, defaultMin: 15, defaultMax: 80 },
      { key: "deviationBps", label: "Deviation", unit: "bps", kind: "float", step: 1, defaultMin: 10, defaultMax: 55 },
      { key: "orderQty", label: "Order Qty", unit: "sh", kind: "int", step: 1, defaultMin: 1, defaultMax: 25 },
    ],
  },
  {
    type: "momentum",
    label: "Momentum",
    params: [
      { key: "fastWindow", label: "Fast Window", unit: "ticks", kind: "int", step: 1, defaultMin: 4, defaultMax: 14 },
      { key: "slowWindow", label: "Slow Window", unit: "ticks", kind: "int", step: 1, defaultMin: 20, defaultMax: 65 },
      { key: "breakoutBps", label: "Breakout", unit: "bps", kind: "float", step: 1, defaultMin: 8, defaultMax: 45 },
      { key: "orderQty", label: "Order Qty", unit: "sh", kind: "int", step: 1, defaultMin: 1, defaultMax: 25 },
      { key: "cooldownTicks", label: "Cooldown", unit: "ticks", kind: "int", step: 1, defaultMin: 3, defaultMax: 15 },
    ],
  },
];

export const buildDefaultParams = (
  desc?: StrategyDescriptor
): Record<string, ParamRange> => {
  const out: Record<string, ParamRange> = {};
  for (const p of desc?.params ?? []) {
    out[p.key] = { min: p.defaultMin, max: p.defaultMax };
  }
  return out;
};

export const INITIAL_SIM_CONFIG: SimConfig = {
  p0Rupees: 2500,
  makerFeeBps: 0.5,
  takerFeeBps: 2.0,
  totalTicks: 2000,
  tickIntervalMs: 2,
  seed: 42,
  cohorts: [
    {
      id: "grp-1",
      name: "Mean Reversion (1.6K–16K)",
      strategyType: "mean_reversion",
      agentCount: 100,
      minCapitalRupees: 1600,
      maxCapitalRupees: 16000,
      params: {
        lookback: { min: 12, max: 65 },
        deviationBps: { min: 8, max: 45 },
        orderQty: { min: 1, max: 3 },
      },
    },
    {
      id: "grp-2",
      name: "Momentum (20K–30K)",
      strategyType: "momentum",
      agentCount: 80,
      minCapitalRupees: 20000,
      maxCapitalRupees: 30000,
      params: {
        fastWindow: { min: 4, max: 12 },
        slowWindow: { min: 18, max: 55 },
        breakoutBps: { min: 8, max: 38 },
        orderQty: { min: 1, max: 5 },
        cooldownTicks: { min: 3, max: 12 },
      },
    },
    {
      id: "grp-3",
      name: "Mean Reversion (16L–20L)",
      strategyType: "mean_reversion",
      agentCount: 40,
      minCapitalRupees: 1600000,
      maxCapitalRupees: 2000000,
      params: {
        lookback: { min: 20, max: 90 },
        deviationBps: { min: 12, max: 60 },
        orderQty: { min: 5, max: 40 },
      },
    },
  ],
};