import { useState } from "react";
import { GoogleSignInButton, useAuth } from "../context/AuthContext";

export function UserAccountBar() {
  const { user, loading, devAuthBypass, logout } = useAuth();
  const [avatarFailed, setAvatarFailed] = useState(false);

  if (loading) {
    return <div className="account-skeleton" aria-label="Loading account" />;
  }

  if (!user) {
    return (
      <div className="account-signin">
        <GoogleSignInButton />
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
          {devAuthBypass && <span className="account-dev-badge">DEV BYPASS</span>}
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