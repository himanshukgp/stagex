import { createContext, useContext, useEffect, useMemo, useState } from "react";
import { TOKEN_STORAGE_KEY, FAMILY_STORAGE_KEY } from "../config";
import { SESSION_EXPIRED_EVENT } from "../api/client";

// AuthContext holds the logged-in family and the JWT. The token is persisted to
// localStorage; api/client.js reads it from there for the Authorization header,
// so components never pass tokens around manually.
const AuthContext = createContext(null);

export function AuthProvider({ children }) {
  const [family, setFamily] = useState(() => {
    const raw = localStorage.getItem(FAMILY_STORAGE_KEY);
    return raw ? JSON.parse(raw) : null;
  });

  // Keep localStorage in sync so a page refresh preserves the session.
  useEffect(() => {
    if (family) localStorage.setItem(FAMILY_STORAGE_KEY, JSON.stringify(family));
    else localStorage.removeItem(FAMILY_STORAGE_KEY);
  }, [family]);

  // True after the server rejected the stored token, until the next login, so
  // the login page can say why the family was signed out.
  const [sessionExpired, setSessionExpired] = useState(false);

  // api/client.js has already removed the token; forget the family too, which
  // makes every protected route redirect to /auth.
  useEffect(() => {
    const onExpired = () => {
      setSessionExpired(true);
      setFamily(null);
    };
    window.addEventListener(SESSION_EXPIRED_EVENT, onExpired);
    return () => window.removeEventListener(SESSION_EXPIRED_EVENT, onExpired);
  }, []);

  const login = (auth) => {
    localStorage.setItem(TOKEN_STORAGE_KEY, auth.token);
    setSessionExpired(false);
    setFamily(auth.family);
  };

  const logout = () => {
    localStorage.removeItem(TOKEN_STORAGE_KEY);
    setSessionExpired(false);
    setFamily(null);
  };

  const value = useMemo(
    () => ({ family, isAuthenticated: !!family, sessionExpired, login, logout }),
    [family, sessionExpired]
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

// useAuth is the hook every component uses to read/change auth state.
export function useAuth() {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error("useAuth must be used within AuthProvider");
  return ctx;
}
