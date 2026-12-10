import React, { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { PricePoint } from "../types/telemetry";

interface Props {
  history: PricePoint[];
  referenceP0: number;
  cohortNames: string[];
}

const COHORT_COLORS = ["#aa00aa", "#d97706", "#008000", "#cc0000", "#0066cc", "#0d9488"];
const DASH_PATTERNS: (string | undefined)[] = [undefined, "7 4", "2 3", "10 4 2 4", "4 4", "12 3"];
const MIN_SCALE = 0.25;
const MAX_SCALE = 16;
const DEFAULT_SCALE = 4;

function readTick(p: any, fallbackIdx: number): number {
  return typeof p?.tick === "number" ? p.tick : fallbackIdx * 10;
}

function readMid(p: any, fallback: number): number {
  const val = typeof p?.mid === "number" ? p.mid : p?.midPrice;
  return typeof val === "number" && val > 0 ? val : fallback;
}

function readBid(p: any, fallback: number): number {
  const val = typeof p?.bid === "number" ? p.bid : p?.bestBid;
  return typeof val === "number" && val > 0 ? val : fallback;
}

function readAsk(p: any, fallback: number): number {
  const val = typeof p?.ask === "number" ? p.ask : p?.bestAsk;
  return typeof val === "number" && val > 0 ? val : fallback;
}

function getCohortPnL(point: any, cohortName: string): number {
  if (point?.cohortPnls && typeof point.cohortPnls[cohortName] === "number") {
    return point.cohortPnls[cohortName];
  }
  if (Array.isArray(point?.cohorts)) {
    const found = point.cohorts.find((c: any) => c.name === cohortName);
    if (found) {
      const val =
        found.totalPnlRupees ??
        found.totalPnL ??
        found.totalPnl ??
        found.mtmPnL ??
        found.pnl;
      if (typeof val === "number") return val;
    }
  }
  return 0;
}

function clampScale(val: number): number {
  return Math.min(MAX_SCALE, Math.max(MIN_SCALE, Number(val.toFixed(2))));
}

export const PriceAndPnlChart: React.FC<Props> = ({ history, referenceP0, cohortNames }) => {
  const scrollRef = useRef<HTMLDivElement | null>(null);
  const zoomAnchorRatioRef = useRef<number | null>(null);

  const [autoFollow, setAutoFollow] = useState(true);
  const [hoverIdx, setHoverIdx] = useState<number | null>(null);
  const [pxPerSample, setPxPerSample] = useState<number>(DEFAULT_SCALE);
  const [fitToView, setFitToView] = useState<boolean>(false);
  const [viewportW, setViewportW] = useState<number>(1180);

  useEffect(() => {
    const el = scrollRef.current;
    if (!el) return;
    const updateWidth = () => {
      if (el.clientWidth > 0) setViewportW(el.clientWidth);
    };
    updateWidth();
    const ro = new ResizeObserver(updateWidth);
    ro.observe(el);
    return () => ro.disconnect();
  }, [history.length >= 2]);

  useLayoutEffect(() => {
    const el = scrollRef.current;
    if (!el) return;

    if (fitToView) {
      el.scrollLeft = 0;
      zoomAnchorRatioRef.current = null;
      return;
    }

    if (autoFollow) {
      el.scrollLeft = el.scrollWidth;
      zoomAnchorRatioRef.current = null;
      return;
    }

    if (zoomAnchorRatioRef.current !== null) {
      const targetCenter = zoomAnchorRatioRef.current * el.scrollWidth;
      el.scrollLeft = Math.max(0, targetCenter - el.clientWidth / 2);
      zoomAnchorRatioRef.current = null;
    }
  }, [history.length, autoFollow, pxPerSample, fitToView, viewportW]);

  const applyScale = (nextScale: number) => {
    const el = scrollRef.current;
    if (el && el.scrollWidth > 0 && !autoFollow && !fitToView) {
      zoomAnchorRatioRef.current = (el.scrollLeft + el.clientWidth / 2) / el.scrollWidth;
    }
    setFitToView(false);
    setPxPerSample(clampScale(nextScale));
  };

  const toggleFitAll = () => {
    setFitToView((prev) => {
      const next = !prev;
      if (!next) {
        setAutoFollow(true);
      }
      return next;
    });
  };

  const handleScroll = () => {
    if (fitToView) return;
    const el = scrollRef.current;
    if (!el) return;
    const distanceFromRight = el.scrollWidth - el.scrollLeft - el.clientWidth;
    setAutoFollow(distanceFromRight <= 48);
  };

  const jumpToLive = () => {
    const el = scrollRef.current;
    if (!el) return;
    setFitToView(false);
    setAutoFollow(true);
    el.scrollTo({ left: el.scrollWidth, behavior: "smooth" });
  };

  const handleWheelZoom = (e: React.WheelEvent<HTMLDivElement>) => {
    if (!e.ctrlKey && !e.altKey) return;
    e.preventDefault();
    const current = fitToView ? Math.max(MIN_SCALE, viewportW / Math.max(1, history.length)) : pxPerSample;
    const factor = e.deltaY < 0 ? 1.25 : 0.8;
    applyScale(current * factor);
  };

  if (history.length < 2) {
    return (
      <div className="panel chart-panel empty-state">
        Waiting for live market ticks from C++20 matching engines...
      </div>
    );
  }

  const yAxisW = 74;
  const priceTop = 14;
  const priceH = 220;
  const priceBottom = priceTop + priceH;

  const pnlTop = priceBottom + 44;
  const pnlH = 155;
  const pnlBottom = pnlTop + pnlH;
  const totalH = pnlBottom + 14;

  const padL = 16;
  const padR = 28;
  const rawPlotW = padL + padR + (history.length - 1) * pxPerSample;
  const plotW = fitToView
    ? Math.max(320, viewportW)
    : Math.max(viewportW, rawPlotW);
  const innerW = Math.max(1, plotW - padL - padR);
  const effectivePxPerSample = innerW / Math.max(1, history.length - 1);

  const series = history.map((p, idx) => {
    const mid = readMid(p, referenceP0);
    return {
      tick: readTick(p, idx),
      mid,
      bid: readBid(p, mid),
      ask: readAsk(p, mid),
    };
  });

  const prices = series.flatMap((s) => [s.mid, s.bid, s.ask, referenceP0]);
  const minP = Math.min(...prices);
  const maxP = Math.max(...prices);
  const spanP = Math.max(maxP - minP, 0.25);
  const loP = minP - spanP * 0.1;
  const hiP = maxP + spanP * 0.1;

  const xAt = (i: number) =>
    padL + (history.length > 1 ? (i / (history.length - 1)) * innerW : 0);
  const yPrice = (val: number) =>
    priceTop + (1 - (val - loP) / (hiP - loP)) * priceH;

  const midLine = series.map((s, i) => `${xAt(i).toFixed(1)},${yPrice(s.mid).toFixed(1)}`).join(" ");
  const bidLine = series.map((s, i) => `${xAt(i).toFixed(1)},${yPrice(s.bid).toFixed(1)}`).join(" ");
  const askLine = series.map((s, i) => `${xAt(i).toFixed(1)},${yPrice(s.ask).toFixed(1)}`).join(" ");
  const p0Y = yPrice(referenceP0);

  const lastFrame = history[history.length - 1] as any;
  const activeNames: string[] =
    cohortNames.length > 0
      ? cohortNames
      : lastFrame?.cohortPnls
      ? Object.keys(lastFrame.cohortPnls)
      : Array.isArray(lastFrame?.cohorts)
      ? lastFrame.cohorts.map((c: any) => String(c.name))
      : [];

  const allPnlVals = history.flatMap((point) =>
    activeNames.map((name: string) => getCohortPnL(point, name))
  );
  allPnlVals.push(0);

  const minPnl = Math.min(...allPnlVals);
  const maxPnl = Math.max(...allPnlVals);
  const spanPnl = Math.max(maxPnl - minPnl, 100);
  const loPnl = minPnl - spanPnl * 0.1;
  const hiPnl = maxPnl + spanPnl * 0.1;

  const yPnl = (val: number) =>
    pnlTop + (1 - (val - loPnl) / (hiPnl - loPnl)) * pnlH;
  const zeroPnlY = yPnl(0);

  const markerIndices: number[] = [];
  let lastMarkerX = -Infinity;
  for (let i = 0; i < series.length; i++) {
    const x = xAt(i);
    if (x - lastMarkerX >= 115) {
      markerIndices.push(i);
      lastMarkerX = x;
    }
  }
  const lastIdx = series.length - 1;
  if (lastIdx > 0 && xAt(lastIdx) - lastMarkerX >= 68) {
    markerIndices.push(lastIdx);
  }

  const formatPnlAxis = (v: number) =>
    Math.abs(v) >= 1000 ? `₹${(v / 1000).toFixed(1)}k` : `₹${v.toFixed(0)}`;

  const handleSvgMouseMove = (e: React.MouseEvent<SVGSVGElement>) => {
    const rect = e.currentTarget.getBoundingClientRect();
    const relX = e.clientX - rect.left - padL;
    const ratio = Math.max(0, Math.min(1, relX / innerW));
    const idx = Math.round(ratio * (history.length - 1));
    setHoverIdx(idx);
  };

  const validHoverIdx =
    hoverIdx !== null && hoverIdx >= 0 && hoverIdx < history.length ? hoverIdx : null;
  const hoverSample = validHoverIdx !== null ? series[validHoverIdx] : null;
  const hoverFrame = validHoverIdx !== null ? history[validHoverIdx] : null;
  const hoverX = validHoverIdx !== null ? xAt(validHoverIdx) : 0;
  const tooltipW = 225;
  const tooltipH = 62 + activeNames.length * 16;
  const tooltipX = hoverX + tooltipW + 18 > plotW ? Math.max(8, hoverX - tooltipW - 12) : hoverX + 12;

  return (
    <div className="panel chart-panel">
      <div className="panel-header chart-top-bar">
        <div className="chart-title-block">
          <span>Endogenous NBBO Price Discovery &amp; Cohort MTM PnL (₹)</span>
          <span className="chart-span-pill">
            {series.length.toLocaleString()} pts • T{series[0].tick} → T{series[lastIdx].tick}
          </span>
        </div>

        <div className="chart-zoom-controls" title="Adjust X-axis time scale (or Ctrl + Wheel on chart)">
          <span className="zoom-label">X-Scale</span>
          <button
            type="button"
            className="zoom-step-btn"
            onClick={() => applyScale((fitToView ? effectivePxPerSample : pxPerSample) * 0.7)}
            title="Zoom Out (compress timeline)"
          >
            −
          </button>
          <input
            type="range"
            className="zoom-slider"
            min={MIN_SCALE}
            max={MAX_SCALE}
            step={0.25}
            value={fitToView ? clampScale(effectivePxPerSample) : pxPerSample}
            onChange={(e) => applyScale(Number(e.target.value))}
          />
          <button
            type="button"
            className="zoom-step-btn"
            onClick={() => applyScale((fitToView ? effectivePxPerSample : pxPerSample) * 1.4)}
            title="Zoom In (expand timeline)"
          >
            +
          </button>
          <span className="zoom-readout">
            {fitToView ? "Fit" : `${pxPerSample.toFixed(pxPerSample < 1 ? 2 : 1)}px`}
          </span>
          <button
            type="button"
            className={`zoom-fit-btn ${fitToView ? "active" : ""}`}
            onClick={toggleFitAll}
            title="Fit entire simulation into viewport width"
          >
            Fit All
          </button>
        </div>

        <div className="legend">
          <span className="dot ask">Ask</span>
          <span className="dot mid">Mid</span>
          <span className="dot bid">Bid</span>
          <span className="dot p0">P₀ ₹{referenceP0.toFixed(2)}</span>
          {activeNames.map((name: string, idx: number) => {
            const latestPnl = getCohortPnL(lastFrame, name);
            return (
              <span key={name} style={{ color: COHORT_COLORS[idx % COHORT_COLORS.length] }}>
                ■ {name} (₹{latestPnl.toFixed(2)})
              </span>
            );
          })}
          {!autoFollow && !fitToView && (
            <button type="button" className="btn-jump-live" onClick={jumpToLive}>
              Live ⇥
            </button>
          )}
        </div>
      </div>

      <div className="chart-scroll-shell">
        <svg
          width={yAxisW}
          height={totalH}
          className="chart-pinned-yaxis"
          aria-hidden="true"
        >
          {[0, 0.5, 1].map((t) => {
            const val = loP + t * (hiP - loP);
            const y = yPrice(val);
            return (
              <text
                key={`py-${t}`}
                x={yAxisW - 8}
                y={y + 4}
                textAnchor="end"
                fill="#333333"
                fontFamily="Verdana, Arial, sans-serif"
                fontSize="10.5"
              >
                ₹{val.toFixed(2)}
              </text>
            );
          })}

          <text
            x={yAxisW - 8}
            y={pnlTop - 14}
            textAnchor="end"
            fill="#3B5998"
            fontFamily="Verdana, Arial, sans-serif"
            fontSize="10"
            fontWeight="700"
          >
            MTM PNL
          </text>

          <text x={yAxisW - 8} y={yPnl(hiPnl) + 4} textAnchor="end" fill="#333333" fontSize="10">
            {formatPnlAxis(hiPnl)}
          </text>
          <text x={yAxisW - 8} y={zeroPnlY + 4} textAnchor="end" fill="#000000" fontWeight="700" fontSize="10">
            ₹0
          </text>
          <text x={yAxisW - 8} y={yPnl(loPnl) + 4} textAnchor="end" fill="#333333" fontSize="10">
            {formatPnlAxis(loPnl)}
          </text>
        </svg>

        <div
          ref={scrollRef}
          className="chart-scroll-track"
          onScroll={handleScroll}
          onWheel={handleWheelZoom}
        >
          <svg
            width={plotW}
            height={totalH}
            style={{ display: "block", cursor: "crosshair" }}
            onMouseMove={handleSvgMouseMove}
            onMouseLeave={() => setHoverIdx(null)}
          >
            {[0, 0.5, 1].map((t) => {
              const val = loP + t * (hiP - loP);
              const y = yPrice(val);
              return (
                <line
                  key={`pg-${t}`}
                  x1={0}
                  y1={y}
                  x2={plotW}
                  y2={y}
                  stroke="#e1e1e1"
                  strokeDasharray="3 3"
                />
              );
            })}

            {markerIndices.map((idx) => {
              const s = series[idx];
              const x = xAt(idx);
              return (
                <g key={`tx-${s.tick}-${idx}`}>
                  <line
                    x1={x}
                    y1={priceTop}
                    x2={x}
                    y2={pnlBottom}
                    stroke="#eaeaea"
                  />
                  <text
                    x={x}
                    y={priceBottom + 16}
                    textAnchor="middle"
                    fill="#555555"
                    fontFamily="Verdana, Arial, sans-serif"
                    fontSize="10"
                  >
                    T{s.tick}
                  </text>
                </g>
              );
            })}

            <line
              x1={0}
              y1={p0Y}
              x2={plotW}
              y2={p0Y}
              stroke="#888888"
              strokeDasharray="4 4"
            />
            <polyline fill="none" stroke="#cc0000" strokeWidth="1.2" opacity="0.8" points={askLine} />
            <polyline fill="none" stroke="#008000" strokeWidth="1.2" opacity="0.8" points={bidLine} />
            <polyline fill="none" stroke="#3B5998" strokeWidth="2.2" points={midLine} />

            <line
              x1={0}
              y1={zeroPnlY}
              x2={plotW}
              y2={zeroPnlY}
              stroke="#999999"
              strokeDasharray="3 3"
            />
            {activeNames.map((name: string, idx: number) => {
              const color = COHORT_COLORS[idx % COHORT_COLORS.length];
              const pts = history
                .map((p, i) => `${xAt(i).toFixed(1)},${yPnl(getCohortPnL(p, name)).toFixed(1)}`)
                .join(" ");
              const lastX = xAt(lastIdx);
              const lastY = yPnl(getCohortPnL(lastFrame, name));
              return (
                <g key={name}>
                  <polyline
                    fill="none"
                    stroke={color}
                    strokeWidth="2"
                    strokeDasharray={DASH_PATTERNS[idx % DASH_PATTERNS.length]}
                    points={pts}
                  />
                  <circle cx={lastX} cy={lastY} r={3.5} fill={color} />
                </g>
              );
            })}

            {hoverSample && hoverFrame && (
              <g pointerEvents="none">
                <line
                  x1={hoverX}
                  y1={priceTop}
                  x2={hoverX}
                  y2={pnlBottom}
                  stroke="#777777"
                  strokeWidth="1"
                  strokeDasharray="3 3"
                />
                <circle
                  cx={hoverX}
                  cy={yPrice(hoverSample.mid)}
                  r={4}
                  fill="#3B5998"
                  stroke="#ffffff"
                  strokeWidth="1.5"
                />

                <g transform={`translate(${tooltipX}, ${priceTop + 6})`}>
                  <rect
                    width={tooltipW}
                    height={tooltipH}
                    rx={3}
                    fill="#ffffff"
                    fillOpacity="0.97"
                    stroke="#b9b9b9"
                  />
                  <text
                    x={10}
                    y={18}
                    fill="#000000"
                    fontFamily="Verdana, Arial, sans-serif"
                    fontSize="11"
                    fontWeight="700"
                  >
                    Tick T{hoverSample.tick}
                  </text>
                  <text
                    x={10}
                    y={35}
                    fill="#3B5998"
                    fontFamily="Verdana, Arial, sans-serif"
                    fontSize="10.5"
                    fontWeight="700"
                  >
                    Mid ₹{hoverSample.mid.toFixed(2)}
                  </text>
                  <text
                    x={10}
                    y={50}
                    fill="#444444"
                    fontFamily="Verdana, Arial, sans-serif"
                    fontSize="10"
                  >
                    Bid ₹{hoverSample.bid.toFixed(2)} / Ask ₹{hoverSample.ask.toFixed(2)}
                  </text>
                  {activeNames.map((name: string, idx: number) => {
                    const pnl = getCohortPnL(hoverFrame, name);
                    const color = COHORT_COLORS[idx % COHORT_COLORS.length];
                    return (
                      <text
                        key={`tip-${name}`}
                        x={10}
                        y={68 + idx * 16}
                        fill={color}
                        fontFamily="Verdana, Arial, sans-serif"
                        fontSize="10.5"
                        fontWeight="700"
                      >
                        ■ {name.slice(0, 18)}: ₹{pnl.toFixed(2)}
                      </text>
                    );
                  })}
                </g>
              </g>
            )}
          </svg>
        </div>
      </div>
    </div>
  );
};