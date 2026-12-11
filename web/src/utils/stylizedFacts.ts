export interface LagPoint {
  lag: number;
  value: number;
}

export interface EmpiricalBin {
  zCenter: number;
  density: number;
}

export interface StylizedMetrics {
  sampleTicks: number;
  excessKurtosis: number;
  returnAutoCorrLag1: number;
  absReturnDecay: LagPoint[];
  orderSignDecay: LagPoint[];
  orderSignMean1To5: number;
  spreadVolatilityCorr: number;
  empiricalBins?: EmpiricalBin[];
}

interface RawTickLike {
  tick?: number;
  midPrice?: number;
  spread?: number;
  volume?: number;
}

const DECAY_LAGS = [1, 2, 3, 4, 5, 8, 10, 15, 20];

export function evaluateStylizedFacts(
  rawHistory: readonly unknown[]
): StylizedMetrics | null {
  const ticks: Required<RawTickLike>[] = [];

  for (const item of rawHistory) {
    if (!item || typeof item !== "object") continue;
    const t = item as RawTickLike;
    if (typeof t.midPrice === "number" && t.midPrice > 0) {
      ticks.push({
        tick: typeof t.tick === "number" ? t.tick : ticks.length,
        midPrice: t.midPrice,
        spread: typeof t.spread === "number" ? t.spread : 0,
        volume: typeof t.volume === "number" ? t.volume : 0,
      });
    }
  }

  if (ticks.length < 30) {
    return null;
  }

  const logReturns: number[] = [];
  const absReturns: number[] = [];
  const spreads: number[] = [];
  const tradeSigns: number[] = [];
  let lastSign = 1.0;

  for (let i = 1; i < ticks.length; i++) {
    const prev = ticks[i - 1];
    const curr = ticks[i];
    if (curr.tick === prev.tick) continue;

    const r = Math.log(curr.midPrice / prev.midPrice);
    logReturns.push(r);
    absReturns.push(Math.abs(r));
    spreads.push(curr.spread);

    const dVol = curr.volume >= prev.volume ? curr.volume - prev.volume : 0;
    if (dVol > 0) {
      if (curr.midPrice > prev.midPrice) lastSign = 1.0;
      else if (curr.midPrice < prev.midPrice) lastSign = -1.0;
      tradeSigns.push(lastSign);
    }
  }

  if (logReturns.length < 25) {
    return null;
  }

  const absReturnDecay: LagPoint[] = DECAY_LAGS.map((lag) => ({
    lag,
    value: Math.max(0, sampleAutoCorr(absReturns, lag)),
  }));

  const orderSignDecay: LagPoint[] = DECAY_LAGS.map((lag) => ({
    lag,
    value: Math.max(0, sampleAutoCorr(tradeSigns, lag)),
  }));

  let signSum1To5 = 0;
  for (let lag = 1; lag <= 5; lag++) {
    signSum1To5 += sampleAutoCorr(tradeSigns, lag);
  }

  return {
    sampleTicks: logReturns.length,
    excessKurtosis: sampleExcessKurtosis(logReturns),
    returnAutoCorrLag1: sampleAutoCorr(logReturns, 1),
    absReturnDecay,
    orderSignDecay,
    orderSignMean1To5: signSum1To5 / 5.0,
    spreadVolatilityCorr: pearsonCorr(spreads, absReturns),
    empiricalBins: buildStandardizedHistogram(logReturns),
  };
}

function sampleExcessKurtosis(xs: number[]): number {
  const n = xs.length;
  if (n < 4) return 0;
  const mean = xs.reduce((a, b) => a + b, 0) / n;
  let m2 = 0;
  let m4 = 0;
  for (const x of xs) {
    const d = x - mean;
    const d2 = d * d;
    m2 += d2;
    m4 += d2 * d2;
  }
  m2 /= n;
  m4 /= n;
  if (m2 <= 1e-18) return 0;
  return m4 / (m2 * m2) - 3.0;
}

function sampleAutoCorr(xs: number[], lag: number): number {
  const n = xs.length;
  if (lag <= 0 || n <= lag + 2) return 0;
  const mean = xs.reduce((a, b) => a + b, 0) / n;
  let num = 0;
  let den = 0;
  for (let i = 0; i < n; i++) {
    const d = xs[i] - mean;
    den += d * d;
    if (i >= lag) {
      num += d * (xs[i - lag] - mean);
    }
  }
  if (den <= 1e-18) return 0;
  return num / den;
}


function pearsonCorr(xs: number[], ys: number[]): number {
  const n = Math.min(xs.length, ys.length);
  if (n < 3) return 0;
  let mx = 0;
  let my = 0;
  for (let i = 0; i < n; i++) {
    mx += xs[i];
    my += ys[i];
  }
  mx /= n;
  my /= n;

  let num = 0;
  let dx2 = 0;
  let dy2 = 0;
  for (let i = 0; i < n; i++) {
    const dx = xs[i] - mx;
    const dy = ys[i] - my;
    num += dx * dy;
    dx2 += dx * dx;
    dy2 += dy * dy;
  }
  const den = Math.sqrt(dx2 * dy2);
  if (den <= 1e-18) return 0;
  return num / den;
}

function buildStandardizedHistogram(xs: number[]): EmpiricalBin[] {
  const n = xs.length;
  if (n < 20) return [];
  const mean = xs.reduce((a, b) => a + b, 0) / n;
  const variance = xs.reduce((acc, x) => acc + (x - mean) ** 2, 0) / n;
  const std = Math.sqrt(variance);
  if (std <= 1e-12) return [];

  const binCount = 18;
  const zMin = -4.5;
  const zMax = 4.5;
  const binWidth = (zMax - zMin) / binCount;
  const counts = new Array<number>(binCount).fill(0);

  for (const x of xs) {
    const z = (x - mean) / std;
    const idx = Math.floor((z - zMin) / binWidth);
    if (idx >= 0 && idx < binCount) {
      counts[idx]++;
    }
  }

  return counts.map((c, idx) => ({
    zCenter: zMin + (idx + 0.5) * binWidth,
    density: c / (n * binWidth),
  }));
}