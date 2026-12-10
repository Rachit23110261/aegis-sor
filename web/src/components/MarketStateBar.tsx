import React from "react";

export interface VenueShareMetric {
  venueId: number;
  label: string;
  bidQty: number;
  askQty: number;
  totalQty: number;
  sharePct: number;
  midPaise: number;
}

export interface MarketStatePayload {
  nbbo: {
    bestBidPaise: number;
    bestAskPaise: number;
    bestBidQty: number;
    bestAskQty: number;
    bestBidVenue: number;
    bestAskVenue: number;
    midPaise: number;
    spreadPaise: number;
    spreadBps: number;
    oneSided: boolean;
  };
  microstructure: {
    ofi: number;
    realizedVolBps: number;
    sessionHighPaise: number;
    sessionLowPaise: number;
    driftBps: number;
  };
  crossVenue: {
    insideBidQty: number;
    insideAskQty: number;
    totalTopDepthQty: number;
    venueShares: VenueShareMetric[];
    dispersionBps: number;
  };
  sor: {
    parentOrders: number;
    childSlices: number;
    executedVol: number;
    fillRatePct: number;
    slippageSavedBps: number;
    riskRejects: number;
  };
}

interface MarketStateBarProps {
  marketState?: MarketStatePayload | null;
  defaultP0Rupees?: number;
}

const fmtRupees = (paise?: number): string => {
  if (!paise || paise <= 0) return "—";
  return `₹${(paise / 100).toLocaleString("en-IN", {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
};

const fmtSigned = (val: number, digits = 2): string => {
  const fixed = val.toFixed(digits);
  return val > 0 ? `+${fixed}` : fixed;
};

const venueTag = (id?: number): string => (id && id > 0 ? `V${id}` : "—");

const styles: Record<string, React.CSSProperties> = {
  grid: {
    display: "grid",
    gridTemplateColumns: "repeat(auto-fit, minmax(250px, 1fr))",
    gap: "12px",
    marginBottom: "14px",
  },
  card: {
    background: "rgba(15, 23, 42, 0.88)",
    border: "1px solid rgba(51, 65, 85, 0.7)",
    borderRadius: "10px",
    padding: "13px 16px",
    display: "flex",
    flexDirection: "column",
    justifyContent: "space-between",
    gap: "6px",
  },
  header: {
    display: "flex",
    alignItems: "center",
    justifyContent: "space-between",
    gap: "8px",
  },
  title: {
    fontSize: "11px",
    fontWeight: 700,
    letterSpacing: "0.08em",
    textTransform: "uppercase",
    color: "#94a3b8",
  },
  badge: {
    fontSize: "10px",
    fontWeight: 700,
    fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace",
    padding: "2px 6px",
    borderRadius: "4px",
  },
  primary: {
    fontSize: "19px",
    fontWeight: 700,
    fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace",
    letterSpacing: "-0.02em",
    color: "#f1f5f9",
    display: "flex",
    alignItems: "baseline",
    gap: "7px",
    flexWrap: "wrap",
  },
  subRow: {
    display: "flex",
    alignItems: "center",
    justifyContent: "space-between",
    gap: "8px",
    fontSize: "12px",
    color: "#94a3b8",
  },
  mono: {
    fontFamily: "ui-monospace, SFMono-Regular, Menlo, monospace",
    color: "#cbd5e1",
  },
};

export const MarketStateBar: React.FC<MarketStateBarProps> = ({
  marketState,
  defaultP0Rupees = 2500,
}) => {
  const defaultPaise = Math.round(defaultP0Rupees * 100);
  const nbbo = marketState?.nbbo;
  const micro = marketState?.microstructure;
  const xVenue = marketState?.crossVenue;
  const sor = marketState?.sor;

  const bidStr = fmtRupees(nbbo?.bestBidPaise);
  const askStr = fmtRupees(nbbo?.bestAskPaise);
  const midStr = fmtRupees(nbbo?.midPaise ?? defaultPaise);
  const spreadRupees = nbbo ? `₹${(nbbo.spreadPaise / 100).toFixed(2)}` : "₹0.00";
  const spreadBps = nbbo ? `${nbbo.spreadBps.toFixed(1)} bps` : "0.0 bps";

  const ofi = micro?.ofi ?? 0;
  const volBps = micro?.realizedVolBps ?? 0;
  const driftBps = micro?.driftBps ?? 0;
  const lowStr = fmtRupees(micro?.sessionLowPaise ?? defaultPaise);
  const highStr = fmtRupees(micro?.sessionHighPaise ?? defaultPaise);

  const insideBidQty = xVenue?.insideBidQty ?? 0;
  const insideAskQty = xVenue?.insideAskQty ?? 0;
  const dispersionBps = xVenue?.dispersionBps ?? 0;
  const shares =
    xVenue?.venueShares && xVenue.venueShares.length > 0
      ? xVenue.venueShares
      : [
          { venueId: 1, label: "V1", bidQty: 0, askQty: 0, totalQty: 0, sharePct: 0, midPaise: 0 },
          { venueId: 2, label: "V2", bidQty: 0, askQty: 0, totalQty: 0, sharePct: 0, midPaise: 0 },
          { venueId: 3, label: "V3", bidQty: 0, askQty: 0, totalQty: 0, sharePct: 0, midPaise: 0 },
        ];

  const parentOrders = sor?.parentOrders ?? 0;
  const childSlices = sor?.childSlices ?? 0;
  const executedVol = sor?.executedVol ?? 0;
  const fillRatePct = sor?.fillRatePct ?? 0;
  const slippageSavedBps = sor?.slippageSavedBps ?? 0;
  const riskRejects = sor?.riskRejects ?? 0;

  return (
    <section className="kpi-strip" style={styles.grid} aria-label="Market State Telemetry">
      {/* 1. CONSOLIDATED NBBO + INSIDE VENUE ATTRIBUTION */}
      <div className="kpi-card" style={styles.card}>
        <div style={styles.header}>
          <span style={styles.title}>Consolidated NBBO</span>
          {nbbo?.oneSided ? (
            <span
              style={{
                ...styles.badge,
                background: "rgba(245, 158, 11, 0.16)",
                color: "#fcd34d",
              }}
            >
              1-SIDED
            </span>
          ) : (
            <span
              style={{
                ...styles.badge,
                background: "rgba(16, 185, 129, 0.16)",
                color: "#6ee7b7",
              }}
            >
              {venueTag(nbbo?.bestBidVenue)} × {venueTag(nbbo?.bestAskVenue)}
            </span>
          )}
        </div>

        <div style={styles.primary}>
          <span style={{ color: "#34d399" }}>{bidStr}</span>
          <span style={{ color: "#475569" }}>/</span>
          <span style={{ color: "#fb7185" }}>{askStr}</span>
        </div>

        <div style={styles.subRow}>
          <span>Mid {midStr}</span>
          <span style={styles.mono}>
            Spread {spreadRupees} ({spreadBps})
          </span>
        </div>
      </div>

      {/* 2. MARKET MICROSTRUCTURE (OFI, VOLATILITY, RANGE) */}
      <div className="kpi-card" style={styles.card}>
        <div style={styles.header}>
          <span style={styles.title}>Market Microstructure</span>
          <span
            style={{
              ...styles.badge,
              background: "rgba(30, 41, 59, 0.9)",
              color: driftBps > 0 ? "#34d399" : driftBps < 0 ? "#fb7185" : "#94a3b8",
            }}
          >
            Drift {fmtSigned(driftBps, 1)} bps
          </span>
        </div>

        <div style={styles.primary}>
          <span
            style={{
              color: ofi > 0.15 ? "#34d399" : ofi < -0.15 ? "#fb7185" : "#f1f5f9",
            }}
          >
            OFI {fmtSigned(ofi, 2)}
          </span>
          <span style={{ color: "#475569" }}>•</span>
          <span style={{ color: "#7dd3fc", fontSize: "16px" }}>
            {volBps.toFixed(1)} bps vol
          </span>
        </div>

        <div style={styles.subRow}>
          <span>Session Range</span>
          <span style={styles.mono}>
            {lowStr} – {highStr}
          </span>
        </div>
      </div>

      {/* 3. CROSS-VENUE LIQUIDITY & DISPERSION */}
      <div className="kpi-card" style={styles.card}>
        <div style={styles.header}>
          <span style={styles.title}>Cross-Venue Liquidity</span>
          <span
            style={{
              ...styles.badge,
              background: "rgba(245, 158, 11, 0.14)",
              color: "#fcd34d",
            }}
          >
            Disp: {dispersionBps.toFixed(1)} bps
          </span>
        </div>

        <div style={styles.primary}>
          <span>
            {insideBidQty.toLocaleString()} × {insideAskQty.toLocaleString()}
          </span>
          <span style={{ fontSize: "12px", fontWeight: 500, color: "#94a3b8" }}>
            sh inside
          </span>
        </div>

        <div style={{ ...styles.subRow, ...styles.mono }}>
          {shares.map((v) => (
            <span key={v.venueId}>
              <span style={{ color: "#94a3b8" }}>{v.label}:</span> {v.sharePct.toFixed(0)}%
            </span>
          ))}
        </div>
      </div>

      {/* 4. SMART ORDER ROUTER + PRE-TRADE RISK STATUS */}
      <div className="kpi-card" style={styles.card}>
        <div style={styles.header}>
          <span style={styles.title}>Smart Order Router</span>
          <span
            style={{
              ...styles.badge,
              background:
                riskRejects > 0 ? "rgba(244, 63, 94, 0.2)" : "rgba(30, 41, 59, 0.9)",
              color: riskRejects > 0 ? "#fda4af" : "#94a3b8",
            }}
          >
            Rejects: {riskRejects.toLocaleString()}
          </span>
        </div>

        <div style={styles.primary}>
          <span style={{ color: slippageSavedBps >= 0 ? "#34d399" : "#fb7185" }}>
            {fmtSigned(slippageSavedBps, 2)} bps
          </span>
          <span style={{ color: "#475569" }}>•</span>
          <span style={{ fontSize: "16px" }}>{fillRatePct.toFixed(1)}% fill</span>
        </div>

        <div style={{ ...styles.subRow, ...styles.mono }}>
          <span>
            {parentOrders.toLocaleString()} → {childSlices.toLocaleString()} slices
          </span>
          <span>Vol: {executedVol.toLocaleString()} sh</span>
        </div>
      </div>
    </section>
  );
};