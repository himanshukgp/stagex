import { useEffect, useRef, useState } from "react";
import { Link, NavLink, useLocation, useNavigate } from "react-router-dom";
import { useAuth } from "../context/AuthContext";
import { initials } from "../components";
import { REFUND_POLICY_PATH } from "../utils/registrationStatus";

// Layout — the sticky StageX top bar plus the routed page content.
//
// Signed in, the avatar opens an account menu with an explicit "Log out"
// (gap analysis #1: tapping the avatar used to log out at once, with only a
// hover tooltip as warning, which phones never show). Below 900px the tab
// bar is hidden by theme.css, so the same menu also carries the navigation:
// before this, a phone had no way to reach My Events or My People at all.
export default function Layout({ children }) {
  const { family, isAuthenticated, logout } = useAuth();
  const navigate = useNavigate();
  const location = useLocation();
  const [menuOpen, setMenuOpen] = useState(false);
  const menuRef = useRef(null);

  const tabs = [
    { to: "/discover", label: "Discover" },
    { to: "/my/events", label: "My Events" },
    { to: "/my/bookings", label: "My Bookings" },
    { to: "/my/people", label: "My People" },
    { to: "/my/certificates", label: "Certificates" },
  ];

  // Close the menu on navigation and on any tap outside it.
  useEffect(() => setMenuOpen(false), [location.pathname]);
  useEffect(() => {
    if (!menuOpen) return undefined;
    const onDown = (e) => {
      if (menuRef.current && !menuRef.current.contains(e.target)) setMenuOpen(false);
    };
    const onKey = (e) => e.key === "Escape" && setMenuOpen(false);
    document.addEventListener("pointerdown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("pointerdown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [menuOpen]);

  const doLogout = () => {
    setMenuOpen(false);
    logout();
    navigate("/auth");
  };

  return (
    <>
      <div
        role="status"
        style={{ background: "var(--navy)", color: "#fff", padding: "8px 16px", textAlign: "center", fontSize: ".8rem", fontWeight: 600 }}
      >
        Demo: no real payment is taken, and bookings here are not valid tickets.
      </div>
      <header className="top">
        <div className="in">
          <NavLink to="/discover" className="logo">
            <span className="mark">✦</span>
            <span>
              StageX
              <small>Participant</small>
            </span>
          </NavLink>

          {isAuthenticated && (
            <nav className="tabs">
              {tabs.map((t) => (
                <NavLink
                  key={t.to}
                  to={t.to}
                  className={({ isActive }) => `tab ${isActive ? "on" : ""}`}
                >
                  {t.label}
                </NavLink>
              ))}
            </nav>
          )}

          {isAuthenticated ? (
            <div className="acct" ref={menuRef}>
              <button
                className="avatar"
                aria-haspopup="menu"
                aria-expanded={menuOpen}
                aria-label={`Account menu for ${family.displayName}`}
                onClick={() => setMenuOpen((o) => !o)}
              >
                {initials(family.displayName) || "SX"}
              </button>
              {menuOpen && (
                <div className="acct-menu" role="menu">
                  <div className="acct-who">
                    <b>{family.displayName}</b>
                    {family.phone && <span className="muted">{family.phone}</span>}
                  </div>
                  <div className="acct-nav">
                    {tabs.map((t) => (
                      <NavLink key={t.to} to={t.to} role="menuitem"
                        className={({ isActive }) => `acct-item ${isActive ? "on" : ""}`}>
                        {t.label}
                      </NavLink>
                    ))}
                  </div>
                  <button className="acct-item acct-logout" role="menuitem" onClick={doLogout}>
                    Log out
                  </button>
                </div>
              )}
            </div>
          ) : (
            <button className="avatar" aria-label="Log in" title="Log in" onClick={() => navigate("/auth")}>
              ⇥
            </button>
          )}
        </div>
      </header>

      <main className="wrap" style={{ padding: "24px 20px 60px" }}>
        {children}
      </main>

      {/* The client's published policies, reachable from every screen. */}
      <footer className="wrap muted" style={{ padding: "0 20px 32px", fontSize: ".78rem" }}>
        <Link to={REFUND_POLICY_PATH}>Cancellation &amp; Refund Policy</Link>
        {" · "}Support: <a href="mailto:info@iigstagex.ai">info@iigstagex.ai</a>
        {" · "}<a href="tel:+919090030088">+91 90900 30088</a>
      </footer>
    </>
  );
}
