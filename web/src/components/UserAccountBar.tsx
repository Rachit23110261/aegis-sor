import { useEffect, useRef, useState } from "react";
import { useAuth } from "../context/AuthContext";

export function UserAccountBar() {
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

  const [avatarFailed, setAvatarFailed] = useState(false);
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

  if (loading) {
    return <div className="account-skeleton" aria-label="Loading account" />;
  }

  if (!user) {
    return (
      <div className="account-signin">
        {googleClientId ? <div ref={googleBtnRef} /> : null}
        {devBypassAvailable && (
          <button
            type="button"
            className="btn"
            onClick={() => void loginAsDev()}
          >
            Dev Sign In
          </button>
        )}
        {authError && <span className="ask">{authError}</span>}
      </div>
    );
  }

  const initial = (user.username || user.email || "U").charAt(0).toUpperCase();

  return (
    <div className="account-bar">
      {user.avatarUrl && !avatarFailed ? (
        <img
          src={user.avatarUrl}
          alt={user.username}
          referrerPolicy="no-referrer"
          onError={() => setAvatarFailed(true)}
          className="account-avatar"
        />
      ) : (
        <div className="account-avatar-fallback">{initial}</div>
      )}

      <div className="account-meta">
        <div className="account-handle-row">
          <span className="account-handle">@{user.username}</span>
          {devBypassAvailable && <span className="account-dev-badge">DEV BYPASS</span>}
        </div>
        <span className="account-email">{user.email}</span>
      </div>

      <button
        type="button"
        onClick={() => void logout()}
        className="account-signout-btn"
      >
        Sign out
      </button>
    </div>
  );
}