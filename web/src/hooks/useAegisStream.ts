import { useCallback, useEffect, useRef, useState } from "react";
import type { SimConfig } from "../types/Strategy";

const MAX_HISTORY = 25_000;

export function useAegisStream() {
  const [data, setData] = useState<any>(null);
  const [history, setHistory] = useState<any[]>([]);
  const [connected, setConnected] = useState(false);
  const [lastError, setLastError] = useState<string | null>(null);
  const wsRef = useRef<WebSocket | null>(null);

  useEffect(() => {
    let disposed = false;
    let reconnectTimer: number | undefined;

    const connect = () => {
      if (disposed) return;
      const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
      const ws = new WebSocket(`${proto}//${window.location.host}/ws`);
      wsRef.current = ws;

      ws.onopen = () => {
        if (!disposed) setConnected(true);
      };

      ws.onmessage = (ev) => {
        if (disposed) return;
        try {
          const parsed = JSON.parse(ev.data);
          setData(parsed);
          if (parsed.tick > 0) {
            setHistory((prev) => {
              const lastTick = prev.length > 0 ? prev[prev.length - 1].tick : 0;
              // Reset buffer automatically if a new simulation session restarted at a lower tick
              const base = parsed.tick < lastTick ? [] : prev;
              const next = [...base, parsed];
              return next.length > MAX_HISTORY ? next.slice(next.length - MAX_HISTORY) : next;
            });
          }
        } catch {
          // Ignore malformed frame
        }
      };

      ws.onclose = () => {
        if (!disposed) {
          setConnected(false);
          reconnectTimer = window.setTimeout(connect, 1000);
        }
      };
    };

    connect();

    return () => {
      disposed = true;
      if (reconnectTimer) window.clearTimeout(reconnectTimer);
      const ws = wsRef.current;
      if (ws) {
        if (ws.readyState === WebSocket.OPEN) {
          ws.close();
        } else if (ws.readyState === WebSocket.CONNECTING) {
          ws.addEventListener("open", () => ws.close(), { once: true });
        }
      }
    };
  }, []);

  const postControl = useCallback(async (path: string, body?: unknown) => {
    setLastError(null);
    const res = await fetch(path, {
      method: "POST",
      headers: body !== undefined ? { "Content-Type": "application/json" } : undefined,
      credentials: "include",
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
    if (!res.ok) {
      const msg = (await res.text()).trim() || `HTTP ${res.status}`;
      setLastError(msg);
      console.error(`Control request ${path} failed (${res.status}):`, msg);
      throw new Error(msg);
    }
  }, []);

  const startSimulation = useCallback(
    async (cfg: SimConfig) => {
      setHistory([]);
      await postControl("/api/control/start", cfg);
    },
    [postControl]
  );

  const stopSimulation = useCallback(
    async () => postControl("/api/control/stop"),
    [postControl]
  );

  const togglePause = useCallback(
    async (paused: boolean) => postControl("/api/control/pause", { paused }),
    [postControl]
  );

  const toggleKillSwitch = useCallback(
    async (active: boolean) => postControl("/api/control/killswitch", { active }),
    [postControl]
  );

  const toggleVenue = useCallback(
    async (venueId: number, active: boolean) =>
      postControl("/api/control/venue", { venueId, active }),
    [postControl]
  );

  return {
    data,
    history,
    connected,
    lastError,
    startSimulation,
    stopSimulation,
    togglePause,
    toggleKillSwitch,
    toggleVenue,
  };
}