import React from "react";
import type { PricePoint } from "../types/telemetry";

interface Props {
  history: PricePoint[];
  referenceP0: number;
  cohortNames: string[];
}

const COHORT_COLORS = ["#a855f7", "#f59e0b", "#10b981", "#ec4899", "#06b6d4", "#eab308"];

export const PriceAndPnlChart: React.FC<Props> = ({ history, referenceP0, cohortNames }) => {
  if (history.length < 2) {
    return (
      <div className="panel chart-panel empty-state">
        Waiting for live market ticks from C++20 matching engines...
      </div>
    );
  }

  const width = 760;
  const priceH = 215;
  const pnlH = 135;
  const padL = 68;
  const padR = 16;
  const padT = 14;
  const padB = 20;
  const plotW = width - padL - padR;

  const prices = history.flatMap((p) => [p.mid, p.bid, p.ask, referenceP0]);
  const minP = Math.min(...prices);
  const maxP = Math.max(...prices);
  const spanP = Math.max(maxP - minP, 0.25);
  const loP = minP - spanP * 0.12;
  const hiP = maxP + spanP * 0.12;

  const xAt = (i: number) => padL + (i / (history.length - 1)) * plotW;
  const yPrice = (val: number) =>
    padT + (1 - (val - loP) / (hiP - loP)) * (priceH - padT - padB);

  const midLine = history.map((p, i) => `${xAt(i).toFixed(1)},${yPrice(p.mid).toFixed(1)}`).join(" ");
  const bidLine = history.map((p, i) => `${xAt(i).toFixed(1)},${yPrice(p.bid).toFixed(1)}`).join(" ");
  const askLine = history.map((p, i) => `${xAt(i).toFixed(1)},${yPrice(p.ask).toFixed(1)}`).join(" ");
  const p0Y = yPrice(referenceP0);

  const activeNames =
    cohortNames.length > 0
      ? cohortNames
      : Object.keys(history[history.length - 1]?.cohortPnls ?? {});

  const allPnlVals = history.flatMap((p) =>
    activeNames.map((name) => p.cohortPnls[name] ?? 0)
  );
  allPnlVals.push(0);

  const minPnl = Math.min(...allPnlVals);
  const maxPnl = Math.max(...allPnlVals);
  const spanPnl = Math.max(maxPnl - minPnl, 100);
  const loPnl = minPnl - spanPnl * 0.12;
  const hiPnl = maxPnl + spanPnl * 0.12;

  const yPnl = (val: number) =>
    12 + (1 - (val - loPnl) / (hiPnl - loPnl)) * (pnlH - 28);
  const zeroPnlY = yPnl(0);

  return (
    <div className="panel chart-panel">
      <div className="panel-header">
        <span>ENDOGENOUS NBBO PRICE DISCOVERY (₹)</span>
        <div className="legend">
          <span className="dot ask">Ask</span>
          <span className="dot mid">Mid</span>
          <span className="dot bid">Bid</span>
          <span className="dot p0">P₀ ₹{referenceP0.toFixed(2)}</span>
        </div>
      </div>

      <svg viewBox={`0 0 ${width} ${priceH}`} className="svg-chart">
        {[0, 0.5, 1].map((t) => {
          const val = loP + t * (hiP - loP);
          const y = yPrice(val);
          return (
            <g key={t}>
              <line x1={padL} y1={y} x2={width - padR} y2={y} stroke="#1f2937" strokeDasharray="3 3" />
              <text x={padL - 8} y={y + 4} textAnchor="end" fill="#9ca3af" fontSize="11">
                ₹{val.toFixed(2)}
              </text>
            </g>
          );
        })}

        <line x1={padL} y1={p0Y} x2={width - padR} y2={p0Y} stroke="#6b7280" strokeDasharray="5 4" />
        <polyline fill="none" stroke="#ef4444" strokeWidth="1.2" opacity="0.75" points={askLine} />
        <polyline fill="none" stroke="#22c55e" strokeWidth="1.2" opacity="0.75" points={bidLine} />
        <polyline fill="none" stroke="#38bdf8" strokeWidth="2.2" points={midLine} />
      </svg>

      <div className="panel-header sub-header">
        <span>SOCIETY COHORT MARK-TO-MARKET PNL (₹)</span>
        <div className="legend">
          {activeNames.map((name, idx) => (
            <span key={name} style={{ color: COHORT_COLORS[idx % COHORT_COLORS.length] }}>
              ● {name}
            </span>
          ))}
        </div>
      </div>

      <svg viewBox={`0 0 ${width} ${pnlH}`} className="svg-chart">
        <line x1={padL} y1={zeroPnlY} x2={width - padR} y2={zeroPnlY} stroke="#374151" strokeDasharray="4 4" />
        <text x={padL - 8} y={yPnl(hiPnl) + 8} textAnchor="end" fill="#9ca3af" fontSize="10">
          ₹{(hiPnl / 1000).toFixed(1)}k
        </text>
        <text x={padL - 8} y={yPnl(loPnl)} textAnchor="end" fill="#9ca3af" fontSize="10">
          ₹{(loPnl / 1000).toFixed(1)}k
        </text>
        {activeNames.map((name, idx) => {
          const pts = history
            .map((p, i) => `${xAt(i).toFixed(1)},${yPnl(p.cohortPnls[name] ?? 0).toFixed(1)}`)
            .join(" ");
          return (
            <polyline
              key={name}
              fill="none"
              stroke={COHORT_COLORS[idx % COHORT_COLORS.length]}
              strokeWidth="2"
              points={pts}
            />
          );
        })}
      </svg>
    </div>
  );
};