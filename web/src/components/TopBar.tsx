interface TopBarProps {
  connected: boolean;
  isRunning: boolean;
  isPaused: boolean;
  tick: number;
  totalTicks: number;
}

export function TopBar({
  connected,
  isRunning,
  isPaused,
  tick,
  totalTicks,
}: TopBarProps) {
  return (
    <header className="topbar">
      <div className="brand">
        <span className="brand-dot" />
        <div>
          <h1>Divisha Pagal H</h1>
          <span className="subtitle">
            MULTI-TENANT C++20 MATCHING &amp; SMART ORDER ROUTER
          </span>
        </div>
      </div>

      <div className="status-group">
        <span className={`badge ${connected ? "ok" : "err"}`}>
          {connected ? "WS CONNECTED" : "WS DISCONNECTED"}
        </span>
        <span
          className={`badge ${isRunning ? (isPaused ? "warn" : "ok") : "idle"}`}
        >
          {isRunning ? (isPaused ? "PAUSED" : "RUNNING") : "IDLE"}
        </span>
        <span className="tick-counter">
          TICK <strong>{tick}</strong> / {totalTicks}
        </span>
      </div>
    </header>
  );
}