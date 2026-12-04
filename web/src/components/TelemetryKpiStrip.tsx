interface TelemetrySnapshot {
  bestBid: number;
  bestBidVenue: number;
  bestAsk: number;
  bestAskVenue: number;
  midPrice: number;
  spread: number;
  ordersSent: number;
  reportsRecv: number;
  fills: number;
  sorParentsRouted: number;
  sorChildrenSent: number;
  volume: number;
  riskChecked: number;
  riskRejected: number;
}

interface TelemetryKpiStripProps {
  data?: TelemetrySnapshot | null;
  fallbackP0: number;
}

export function TelemetryKpiStrip({ data, fallbackP0 }: TelemetryKpiStripProps) {
  return (
    <section className="kpi-grid">
      <div className="kpi-card">
        <span className="kpi-label">CONSOLIDATED NBBO</span>
        <div className="nbbo-row">
          <span className="bid">
            {data && data.bestBid > 0 ? `₹${data.bestBid.toFixed(2)}` : "—"}
            {data && data.bestBidVenue > 0 && <small> [V{data.bestBidVenue}]</small>}
          </span>
          <span className="sep">/</span>
          <span className="ask">
            {data && data.bestAsk > 0 ? `₹${data.bestAsk.toFixed(2)}` : "—"}
            {data && data.bestAskVenue > 0 && <small> [V{data.bestAskVenue}]</small>}
          </span>
        </div>
        <span className="kpi-sub">
          Mid ₹{(data?.midPrice ?? fallbackP0).toFixed(2)} • Spread ₹
          {(data?.spread ?? 0).toFixed(2)}
        </span>
      </div>

      <div className="kpi-card">
        <span className="kpi-label">GATEWAY WIRE FLOW</span>
        <div className="kpi-val">{(data?.ordersSent ?? 0).toLocaleString()}</div>
        <span className="kpi-sub">
          Reports: {(data?.reportsRecv ?? 0).toLocaleString()} • Fills:{" "}
          {(data?.fills ?? 0).toLocaleString()}
        </span>
      </div>

      <div className="kpi-card">
        <span className="kpi-label">SMART ORDER ROUTER</span>
        <div className="kpi-val">
          {(data?.sorParentsRouted ?? 0).toLocaleString()}{" "}
          <small>→ {(data?.sorChildrenSent ?? 0).toLocaleString()} slices</small>
        </div>
        <span className="kpi-sub">
          Executed Vol: {(data?.volume ?? 0).toLocaleString()} sh
        </span>
      </div>

      <div className="kpi-card">
        <span className="kpi-label">PRE-TRADE RISK GUARD</span>
        <div className="kpi-val">{(data?.riskChecked ?? 0).toLocaleString()}</div>
        <span className="kpi-sub">
          Rejects:{" "}
          <strong className="ask">
            {(data?.riskRejected ?? 0).toLocaleString()}
          </strong>
        </span>
      </div>
    </section>
  );
}