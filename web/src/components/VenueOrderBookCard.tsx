import { VENUE_NAMES } from "../constants/simulation";
import { fmtRupeesFromPaise } from "../utils/formatters";

export interface OrderBookLevel {
  price: number;
  qty: number;
}

export interface VenueTelemetry {
  venueId: number;
  active: boolean;
  stale: boolean;
  gapCount: number;
  bestBid: number;
  bestAsk: number;
  bids: OrderBookLevel[];
  asks: OrderBookLevel[];
}

interface VenueOrderBookCardProps {
  venue: VenueTelemetry;
  onToggleVenue: (venueId: number, active: boolean) => void;
}

export function VenueOrderBookCard({
  venue,
  onToggleVenue,
}: VenueOrderBookCardProps) {
  return (
    <div className={`panel venue-card ${!venue.active ? "isolated" : ""}`}>
      <div className="panel-header">
        <div>
          <strong>{VENUE_NAMES[venue.venueId] ?? `VENUE ${venue.venueId}`}</strong>
          {venue.stale && (
            <span className="stale-tag">STALE (Gaps: {venue.gapCount})</span>
          )}
        </div>
        <button
          type="button"
          className={`pill-btn ${venue.active ? "active" : "off"}`}
          onClick={() => onToggleVenue(venue.venueId, !venue.active)}
        >
          {venue.active ? "ACTIVE" : "ISOLATED"}
        </button>
      </div>

      <div className="venue-tob">
        <span className="bid">Bid {fmtRupeesFromPaise(venue.bestBid)}</span>
        <span className="ask">Ask {fmtRupeesFromPaise(venue.bestAsk)}</span>
      </div>

      <div className="ladder">
        <div className="ladder-col">
          <div className="ladder-title">BIDS</div>
          {venue.bids.length === 0 && <div className="empty-lvl">—</div>}
          {venue.bids.map((lvl) => (
            <div key={lvl.price} className="lvl-row bid-row">
              <span>{(lvl.price / 100).toFixed(2)}</span>
              <span>{lvl.qty}</span>
            </div>
          ))}
        </div>

        <div className="ladder-col">
          <div className="ladder-title">ASKS</div>
          {venue.asks.length === 0 && <div className="empty-lvl">—</div>}
          {venue.asks.map((lvl) => (
            <div key={lvl.price} className="lvl-row ask-row">
              <span>{(lvl.price / 100).toFixed(2)}</span>
              <span>{lvl.qty}</span>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}