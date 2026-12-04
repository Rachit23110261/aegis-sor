import { useCallback, useEffect, useRef, useState } from "react";
import type { PricePoint, SimConfig, TickTelemetry } from "../types/telemetry";

const API_BASE = "http://localhost:8080";
const WS_URL = "ws://localhost:8080/ws";
const MAX_HISTORY = 300;

export function useAegisStream() {
  const [data, setData] = useState<TickTelemetry | null>(null);
  const [history, setHistory] = useState<PricePoint[]>([]);
  const [connected, setConnected] = useState(false);
  const wsRef = useRef<WebSocket | null>(null);

  useEffect(() => {
    let disposed = false;
    let reconnectTimer: number | undefined;

    const connect = () => {
      if (disposed) return;
      const ws = new WebSocket(WS_URL);
      wsRef.current = ws;

      ws.onopen = () => {
        if (!disposed) setConnected(true);
      };

      ws.onmessage = (ev) => {
        if (disposed) return;
        try {
          const frame = JSON.parse(ev.data) as TickTelemetry;
          if (!frame || typeof frame.tick !== "number") return;

          setData(frame);

          if (frame.tick > 0 && frame.midPrice > 0) {
            const cohortPnls: Record<string, number> = {};
            for (const c of frame.cohorts ?? []) {
              cohortPnls[c.name] = c.totalPnlRupees ?? 0;
            }

            const point: PricePoint = {
              tick: frame.tick,
              mid: frame.midPrice,
              bid: frame.bestBid > 0 ? frame.bestBid : frame.midPrice,
              ask: frame.bestAsk > 0 ? frame.bestAsk : frame.midPrice,
              cohortPnls,
            };

            setHistory((prev) => {
              // Reset chart buffer automatically when a new session starts at lower tick
              if (prev.length > 0 && frame.tick < prev[prev.length - 1].tick) {
                return [point];
              }
              const next = [...prev, point];
              return next.length > MAX_HISTORY ? next.slice(next.length - MAX_HISTORY) : next;
            });
          }
        } catch {
          // Ignore malformed frames
        }
      };

      ws.onclose = () => {
        if (disposed) return;
        setConnected(false);
        reconnectTimer = window.setTimeout(connect, 1000);
      };

      ws.onerror = () => {
        ws.close();
      };
    };

    connect();

    return () => {
      disposed = true;
      if (reconnectTimer !== undefined) window.clearTimeout(reconnectTimer);
      wsRef.current?.close();
    };
  }, []);

  const startSimulation = useCallback(async (cfg: SimConfig) => {
    setHistory([]);
    await fetch(`${API_BASE}/api/control/start`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(cfg),
    });
  }, []);

  const stopSimulation = useCallback(async () => {
    await fetch(`${API_BASE}/api/control/stop`, { method: "POST" });
  }, []);

  const togglePause = useCallback(async (pause: boolean) => {
    const endpoint = pause ? "/api/control/pause" : "/api/control/resume";
    await fetch(`${API_BASE}${endpoint}`, { method: "POST" });
  }, []);

  const toggleKillSwitch = useCallback(async (active: boolean) => {
    await fetch(`${API_BASE}/api/control/kill-switch`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ active }),
    });
  }, []);

  const toggleVenue = useCallback(async (venueId: number, active: boolean) => {
    await fetch(`${API_BASE}/api/control/venue`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ venueId, active }),
    });
  }, []);

  return {
    data,
    history,
    connected,
    startSimulation,
    stopSimulation,
    togglePause,
    toggleKillSwitch,
    toggleVenue,
  };
}