import type { SimConfig } from "../types/telemetry";

interface ControlBarProps {
  cfg: SimConfig;
  isRunning: boolean;
  isPaused: boolean;
  killSwitch: boolean;
  connected: boolean;
  onUpdateConfig: (patch: Partial<SimConfig>) => void;
  onLaunch: () => void;
  onTogglePause: () => void;
  onStop: () => void;
  onToggleKillSwitch: () => void;
}

export function ControlBar({
  cfg,
  isRunning,
  isPaused,
  killSwitch,
  connected,
  onUpdateConfig,
  onLaunch,
  onTogglePause,
  onStop,
  onToggleKillSwitch,
}: ControlBarProps) {
  const makerFeeBps = cfg.makerFeeBps ?? 0.5;
  const takerFeeBps = cfg.takerFeeBps ?? 2.0;

  const activePreset =
    makerFeeBps === 0 && takerFeeBps === 0
      ? "0-0"
      : makerFeeBps === 0.5 && takerFeeBps === 2.0
        ? "0.5-2"
        : makerFeeBps === 0.5 && takerFeeBps === 3.0
          ? "0.5-3"
          : "custom";

  const handlePresetChange = (preset: string) => {
    if (preset === "0-0") {
      onUpdateConfig({ makerFeeBps: 0, takerFeeBps: 0 });
    } else if (preset === "0.5-2") {
      onUpdateConfig({ makerFeeBps: 0.5, takerFeeBps: 2.0 });
    } else if (preset === "0.5-3") {
      onUpdateConfig({ makerFeeBps: 0.5, takerFeeBps: 3.0 });
    }
  };

  return (
    <section className="panel control-bar">
      <div className="config-fields">
        <label>
          <span>P₀ (₹)</span>
          <input
            type="number"
            step="10"
            value={cfg.p0Rupees}
            disabled={isRunning}
            onChange={(e) => onUpdateConfig({ p0Rupees: Number(e.target.value) })}
          />
        </label>
        <label>
          <span>Fee Schedule</span>
          <select
            value={activePreset}
            disabled={isRunning}
            onChange={(e) => handlePresetChange(e.target.value)}
          >
            <option value="0.5-2">0.5 / 2.0 bps (Standard)</option>
            <option value="0-0">0 / 0 bps (Zero-Sum)</option>
            <option value="0.5-3">0.5 / 3.0 bps (Intraday + STT)</option>
            <option value="custom">Custom (bps)</option>
          </select>
        </label>
        <label>
          <span>Maker (bps)</span>
          <input
            type="number"
            min="0"
            step="0.1"
            value={makerFeeBps}
            disabled={isRunning}
            onChange={(e) =>
              onUpdateConfig({ makerFeeBps: Math.max(0, Number(e.target.value)) })
            }
          />
        </label>
        <label>
          <span>Taker (bps)</span>
          <input
            type="number"
            min="0"
            step="0.1"
            value={takerFeeBps}
            disabled={isRunning}
            onChange={(e) =>
              onUpdateConfig({ takerFeeBps: Math.max(0, Number(e.target.value)) })
            }
          />
        </label>
        <label>
          <span>Total Ticks</span>
          <input
            type="number"
            min="100"
            step="500"
            value={cfg.totalTicks}
            disabled={isRunning}
            onChange={(e) => onUpdateConfig({ totalTicks: Number(e.target.value) })}
          />
        </label>
        <label>
          <span>Pace (ms)</span>
          <input
            type="number"
            min="0"
            max="500"
            value={cfg.tickIntervalMs}
            disabled={isRunning}
            onChange={(e) =>
              onUpdateConfig({ tickIntervalMs: Number(e.target.value) })
            }
          />
        </label>
        <label>
          <span>Seed</span>
          <input
            type="number"
            value={cfg.seed}
            disabled={isRunning}
            onChange={(e) => onUpdateConfig({ seed: Number(e.target.value) })}
          />
        </label>
      </div>

      <div className="action-buttons">
        {!isRunning ? (
          <button
            type="button"
            className="btn primary"
            onClick={onLaunch}
            disabled={!connected}
          >
            Launch Simulation
          </button>
        ) : (
          <>
            <button type="button" className="btn warn" onClick={onTogglePause}>
              {isPaused ? "Resume" : "Pause"}
            </button>
            <button type="button" className="btn danger" onClick={onStop}>
              Stop
            </button>
          </>
        )}

        <button
          type="button"
          className={`btn ${killSwitch ? "danger active-kill" : "outline-danger"}`}
          onClick={onToggleKillSwitch}
        >
          {killSwitch ? "RESET KILL-SWITCH" : "KILL-SWITCH"}
        </button>
      </div>
    </section>
  );
}