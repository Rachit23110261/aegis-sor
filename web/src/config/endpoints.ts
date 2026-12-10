const apiBase = (import.meta.env.VITE_API_BASE_URL || "").replace(/\/$/, "");

export function apiUrl(path: string): string {
  const normalized = path.startsWith("/") ? path : `/${path}`;
  return `${apiBase}${normalized}`;
}

export function wsUrl(path = "/ws"): string {
  const normalized = path.startsWith("/") ? path : `/${path}`;
  const explicitWs = (import.meta.env.VITE_WS_URL || "").replace(/\/$/, "");
  if (explicitWs) {
    return explicitWs.endsWith(normalized) ? explicitWs : `${explicitWs}${normalized}`;
  }
  if (apiBase) {
    const derivedWsBase = apiBase.replace(/^http(s?):\/\//, "ws$1://");
    return `${derivedWsBase}${normalized}`;
  }
  const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${window.location.host}${normalized}`;
}