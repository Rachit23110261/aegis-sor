import { apiUrl } from "../config/endpoints";

export async function apiFetch(path: string, init: RequestInit = {}) {
  const res = await fetch(apiUrl(path), {
    ...init,
    credentials: "include",
    headers: {
      ...(init.body !== undefined ? { "Content-Type": "application/json" } : {}),
      ...(init.headers ?? {}),
    },
  });
  return res;
}