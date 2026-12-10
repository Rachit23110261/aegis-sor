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
    gridTemplateColumns: "repeat(auto-fit, minmax(240px, 1fr))",
    gap: "8px",
    marginBottom: "10px",
  },
  card: {
    background: "#ffffff",
    border: "1px solid #b9b9b9",
    borderRadius: "6px",
    padding: "8px 10px",
    display: "flex",
    flexDirection: "column",
    justifyContent: "space-between",
    gap: "4px",
  },
  header: {
    display: "flex",
    alignItems: "center",
    justifyContent: "space-between",
    gap: "6px",
    paddingBottom: "4px",
    borderBottom: "1px solid #e1e1e1",
  },
  title: {
    fontFamily: "Verdana, Arial, sans-serif",
    fontSize: "11px",
    fontWeight: 700,
    color: "#3B5998",
  },
  badge: {
    fontSize: "10.5px",
    fontWeight: 700,
    fontFamily: '"Courier New", Courier, monospace',
    padding: "1px 5px",
    borderRadius: "2px",
    background: "#f8f8f8",
    border: "1px solid #e1e1e1",
  },
  primary: {
    fontSize: "15px",
    fontWeight: 700,
    fontFamily: '"Courier New", Courier, monospace',
    color: "#000000",
    display: "flex",
    alignItems: "baseline",
    gap: "6px",
    flexWrap: "wrap",
    paddingTop: "2px",
  },
  subRow: {
    display: "flex",
    alignItems: "center",
    justifyContent: "space-between",
    gap: "6px",
    fontFamily: "Verdana, Arial, sans-serif",
    fontSize: "11px",
    color: "#555555",
  },
  mono: {
    fontFamily: '"Courier New", Courier, monospace',
    color: "#000000",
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
                background: "#ffffdd",
                borderColor: "#d4a72c",
                color: "#cc6600",
              }}
            >
              1-SIDED
            </span>
          ) : (
            <span
              style={{
                ...styles.badge,
                background: "#f2fbf2",
                borderColor: "#a7d7a7",
                color: "#008000",
              }}
            >
              {venueTag(nbbo?.bestBidVenue)} × {venueTag(nbbo?.bestAskVenue)}
            </span>
          )}
        </div>

        <div style={styles.primary}>
          <span style={{ color: "#008000" }}>{bidStr}</span>
          <span style={{ color: "#888888" }}>/</span>
          <span style={{ color: "#cc0000" }}>{askStr}</span>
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
              color: driftBps > 0 ? "#008000" : driftBps < 0 ? "#cc0000" : "#555555",
            }}
          >
            Drift {fmtSigned(driftBps, 1)} bps
          </span>
        </div>

        <div style={styles.primary}>
          <span
            style={{
              color: ofi > 0.15 ? "#008000" : ofi < -0.15 ? "#cc0000" : "#000000",
            }}
          >
            OFI {fmtSigned(ofi, 2)}
          </span>
          <span style={{ color: "#888888" }}>•</span>
          <span style={{ color: "#3B5998", fontSize: "14px" }}>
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
              color: dispersionBps > 5 ? "#cc6600" : "#555555",
            }}
          >
            Disp: {dispersionBps.toFixed(1)} bps
          </span>
        </div>

        <div style={styles.primary}>
          <span>
            {insideBidQty.toLocaleString()} × {insideAskQty.toLocaleString()}
          </span>
          <span
            style={{
              fontFamily: "Verdana, Arial, sans-serif",
              fontSize: "11px",
              fontWeight: 400,
              color: "#555555",
            }}
          >
            sh inside
          </span>
        </div>

        <div style={{ ...styles.subRow, ...styles.mono }}>
          {shares.map((v) => (
            <span key={v.venueId}>
              <span style={{ color: "#555555" }}>{v.label}:</span> {v.sharePct.toFixed(0)}%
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
              background: riskRejects > 0 ? "#fff4f4" : "#f8f8f8",
              borderColor: riskRejects > 0 ? "#e0a0a0" : "#e1e1e1",
              color: riskRejects > 0 ? "#cc0000" : "#555555",
            }}
          >
            Rejects: {riskRejects.toLocaleString()}
          </span>
        </div>

        <div style={styles.primary}>
          <span style={{ color: slippageSavedBps >= 0 ? "#008000" : "#cc0000" }}>
            {fmtSigned(slippageSavedBps, 2)} bps
          </span>
          <span style={{ color: "#888888" }}>•</span>
          <span style={{ fontSize: "14px" }}>{fillRatePct.toFixed(1)}% fill</span>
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