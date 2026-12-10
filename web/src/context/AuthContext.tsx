import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useState,
  type ReactNode,
} from "react";

import { apiUrl } from "../config/endpoints";

export interface AuthUser {
  id: string;
  email: string;
  username: string;
  displayName?: string;
  avatarUrl?: string;
}

interface AuthContextValue {
  user: AuthUser | null;
  loading: boolean;
  googleClientId: string;
  devBypassAvailable: boolean;
  authError: string | null;
  loginWithGoogle: (credential: string) => Promise<void>;
  loginAsDev: () => Promise<void>;
  logout: () => Promise<void>;
  refreshAuth: () => Promise<void>;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<AuthUser | null>(null);
  const [loading, setLoading] = useState(true);
  const [googleClientId, setGoogleClientId] = useState<string>(
    (import.meta.env.VITE_GOOGLE_CLIENT_ID as string | undefined)?.trim() ?? ""
  );
  const [devBypassAvailable, setDevBypassAvailable] = useState(false);
  const [authError, setAuthError] = useState<string | null>(null);

  
  const refreshAuth = useCallback(async () => {
    try {
      const res = await fetch(apiUrl("/api/auth/me"), { credentials: "include" });
      if (res.ok) {
        const body = await res.json();
        setUser(body.user ?? null);
        if (body.googleClientId) {
          setGoogleClientId(String(body.googleClientId).trim());
        }
        setDevBypassAvailable(Boolean(body.devBypassAvailable));
      } else {
        setUser(null);
      }
    } catch {
      setUser(null);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void refreshAuth();
  }, [refreshAuth]);

  const loginWithGoogle = useCallback(async (credential: string) => {
    setAuthError(null);
    const res = await fetch(apiUrl("/api/auth/google"), {
  method: "POST",
  headers: { "Content-Type": "application/json" },
  credentials: "include",
  body: JSON.stringify({ credential }),
});
    const body = await res.json().catch(() => ({}));
    if (!res.ok) {
      const msg = body.error || "Google sign-in failed";
      setAuthError(msg);
      throw new Error(msg);
    }
    setUser(body.user ?? null);
  }, []);

  const loginAsDev = useCallback(async () => {
    setAuthError(null);
    const res = await fetch(apiUrl("/api/auth/dev-login"), {
  method: "POST",
  credentials: "include",
})
    const body = await res.json().catch(() => ({}));
    if (!res.ok) {
      const msg = body.error || "Dev sign-in failed";
      setAuthError(msg);
      return;
    }
    setUser(body.user ?? null);
  }, []);

  const logout = useCallback(async () => {
    setAuthError(null);
    try {
      await fetch(apiUrl("/api/auth/logout"), {
  method: "POST",
  credentials: "include",
});
    } finally {
      setUser(null);
    }
  }, []);

  return (
    <AuthContext.Provider
      value={{
        user,
        loading,
        googleClientId,
        devBypassAvailable,
        authError,
        loginWithGoogle,
        loginAsDev,
        logout,
        refreshAuth,
      }}
    >
      {children}
    </AuthContext.Provider>
  );
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error("useAuth must be used inside AuthProvider");
  }
  return ctx;
}