import { useEffect, useRef } from "react";
import { useAuth } from "../context/AuthContext";

interface TopBarProps {
  connected: boolean;
  isRunning: boolean;
  isPaused: boolean;
  tick: number;
  totalTicks: number;
}

declare global {
  interface Window {
    google?: {
      accounts?: {
        id?: {
          initialize: (cfg: {
            client_id: string;
            callback: (resp: { credential?: string }) => void;
          }) => void;
          renderButton: (
            el: HTMLElement,
            opts: Record<string, unknown>
          ) => void;
        };
      };
    };
  }
}

export function TopBar({
  connected,
  isRunning,
  isPaused,
  tick,
  totalTicks,
}: TopBarProps) {
  const {
    user,
    loading,
    googleClientId,
    devBypassAvailable,
    authError,
    loginWithGoogle,
    loginAsDev,
    logout,
  } = useAuth();

  const googleBtnRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (loading || user || !googleClientId) return;

    let cancelled = false;

    const mountGoogleButton = () => {
      if (cancelled || !googleBtnRef.current || !window.google?.accounts?.id) {
        return;
      }
      googleBtnRef.current.innerHTML = "";
      window.google.accounts.id.initialize({
        client_id: googleClientId,
        callback: (resp) => {
          if (resp.credential) {
            void loginWithGoogle(resp.credential);
          }
        },
      });
      window.google.accounts.id.renderButton(googleBtnRef.current, {
        theme: "filled_black",
        size: "medium",
        shape: "pill",
        text: "signin_with",
      });
    };

    if (window.google?.accounts?.id) {
      mountGoogleButton();
      return () => {
        cancelled = true;
      };
    }

    const existingScript = document.querySelector<HTMLScriptElement>(
      'script[src="https://accounts.google.com/gsi/client"]'
    );
    if (existingScript) {
      existingScript.addEventListener("load", mountGoogleButton, { once: true });
      return () => {
        cancelled = true;
      };
    }

    const script = document.createElement("script");
    script.src = "https://accounts.google.com/gsi/client";
    script.async = true;
    script.defer = true;
    script.onload = mountGoogleButton;
    document.head.appendChild(script);

    return () => {
      cancelled = true;
    };
  }, [loading, user, googleClientId, loginWithGoogle]);

  const initial = (
    user?.username?.[0] ??
    user?.displayName?.[0] ??
    user?.email?.[0] ??
    "Q"
  ).toUpperCase();

  return (
    <header className="topbar">
      <div className="brand">
        <span className="brand-mark">AEGIS // SOR</span>
        <span className="brand-sub">MULTI-VENUE EXECUTION &amp; ALPHA LAB</span>
      </div>

      <div className="topbar-right">
        <div className="status-group">
          <span className={`pill ${connected ? "ok" : "err"}`}>
            {connected ? "WS CONNECTED" : "WS OFFLINE"}
          </span>
          <span className={`pill ${isRunning ? (isPaused ? "warn" : "ok") : "idle"}`}>
            {isRunning ? (isPaused ? "PAUSED" : "LIVE") : "IDLE"} • T{tick}
            {totalTicks > 0 ? ` / ${totalTicks}` : ""}
          </span>
        </div>

        {!loading && user ? (
          <div className="user-pill">
            {user.avatarUrl ? (
              <img
                src={user.avatarUrl}
                alt={user.username}
                className="user-avatar"
                referrerPolicy="no-referrer"
              />
            ) : (
              <span className="user-avatar-fallback">{initial}</span>
            )}
            <div className="user-meta">
              <span className="user-handle">@{user.username}</span>
              <span className="user-email">{user.email}</span>
            </div>
            <button
              type="button"
              className="btn-signout"
              onClick={() => void logout()}
            >
              Sign out
            </button>
          </div>
        ) : !loading ? (
          <div className="signin-controls" style={{ display: "flex", alignItems: "center", gap: 8 }}>
            {googleClientId ? (
              <div ref={googleBtnRef} />
            ) : (
              <span className="muted" style={{ fontSize: 11 }}>
                Set GOOGLE_CLIENT_ID in .env for Google OAuth
              </span>
            )}
            {devBypassAvailable && (
              <button
                type="button"
                className="btn"
                onClick={() => void loginAsDev()}
              >
                Dev Sign In
              </button>
            )}
            {authError && (
              <span className="ask" style={{ fontSize: 11 }}>
                {authError}
              </span>
            )}
          </div>
        ) : null}
      </div>
    </header>
  );
}