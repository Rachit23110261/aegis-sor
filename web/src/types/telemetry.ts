import type { MarketStatePayload } from "../components/MarketStateBar";

export interface DepthLevel {
  price: number; // in paise
  qty: number;
}


export interface VenueBookSnapshot {
  venueId: number;
  active: boolean;
  stale: boolean;
  gapCount: number;
  bestBid: number;
  bestAsk: number;
  bids: DepthLevel[];
  asks: DepthLevel[];
}

export interface CohortMetrics {
  name: string;
  agentCount: number;
  totalPnlRupees: number;
  netInventory: number;
  totalCashRupees: number;
  totalFeesRupees: number;
}

export interface ParamRange {
  min: number;
  max: number;
}

export interface StrategyParamSpec {
  key: string;
  label: string;
  unit: string;
  kind: "int" | "float";
  step: number;
  defaultMin: number;
  defaultMax: number;
}

export interface StrategyDescriptor {
  type: string;
  label: string;
  params: StrategyParamSpec[];
}

export interface CohortSpec {
  id: string;
  name: string;
  strategyType: string;
  agentCount: number;
  minCapitalRupees: number;
  maxCapitalRupees: number;
  params: Record<string, ParamRange>;
}

export interface SimConfig {
  p0Rupees: number;
  makerFeeBps: number;
  takerFeeBps: number;
  cohorts: CohortSpec[];
  totalTicks: number;
  tickIntervalMs: number;
  seed: number;
}

export interface TickTelemetry {
  timestampMs: number;
  tick: number;
  totalTicks: number;
  running: boolean;
  paused: boolean;
  killSwitch: boolean;
  referenceP0: number;
  midPrice: number;
  bestBid: number;
  bestBidVenue: number;
  bestAsk: number;
  bestAskVenue: number;
  spread: number;
  ordersSent: number;
  reportsRecv: number;
  fills: number;
  volume: number;
  sorParentsRouted: number;
  sorChildrenSent: number;
  riskChecked: number;
  riskRejected: number;
  venues: VenueBookSnapshot[];
  cohorts: CohortMetrics[];
  marketState?: MarketStatePayload;
  totalFeesCollectedRupees: number;
makerFeeBps: number;
takerFeeBps: number;
}

export interface PricePoint {
  tick: number;
  mid: number;
  bid: number;
  ask: number;
  cohortPnls: Record<string, number>;
}