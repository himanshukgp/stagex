import { useRef, useState } from "react";
import { useNavigate } from "react-router-dom";
import { authApi } from "../api/endpoints";
import { FIREBASE_SIGNUP_CONFIG } from "../config";
import { useAuth } from "../context/AuthContext";
import { Button, Field, Panel, Alert } from "../components";

// AuthPage — phone + OTP registration and dual (password / OTP) login, matching
// ClientDesignWeb §3. In development the backend returns the OTP, which we show
// as a hint so the flow is testable without an SMS gateway.
export default function AuthPage() {
  const { login, sessionExpired } = useAuth();
  const navigate = useNavigate();
  const [mode, setMode] = useState("login"); // login | register
  // OTP login stays off until real SMS delivery exists; see auth/service.go.
  const loginMethod = "password";

  const [phone, setPhone] = useState("");
  const [name, setName] = useState("");
  const [password, setPassword] = useState("");
  const [otp, setOtp] = useState("");
  const [otpSent, setOtpSent] = useState(false);
  const [devOtp, setDevOtp] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const captcha = useRef(null);
  const challenge = useRef(null);
  const verifiedCode = useRef(null);
  const firebaseSignup = mode === "register" && FIREBASE_SIGNUP_CONFIG;
  const purpose = mode === "register" ? "register" : "login";

  const resetOtp = () => {
    challenge.current = null;
    verifiedCode.current = null;
    setOtpSent(false);
    setOtp("");
    setDevOtp("");
  };

  const sendOtp = async () => {
    setError("");
    setBusy(true);
    try {
      resetOtp();
      if (firebaseSignup) {
        const { sendFirebaseSignupCode } = await import("../utils/firebasePhone");
        challenge.current = await sendFirebaseSignupCode(firebaseSignup, phone, captcha.current);
        setOtpSent(true);
        return;
      }
      const res = await authApi.sendOtp(phone, purpose);
      setOtpSent(true);
      if (res.devOtp) {
        setDevOtp(res.devOtp);
        setOtp(res.devOtp); // pre-fill in dev for convenience
      }
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  };

  const submit = async () => {
    setError("");
    setBusy(true);
    try {
      let auth;
      if (mode === "register") {
        let proof = { otp };
        if (firebaseSignup) {
          if (!challenge.current) throw new Error("Request a new verification code.");
          if (verifiedCode.current?.code !== otp) {
            const { confirmFirebaseSignupCode } = await import("../utils/firebasePhone");
            const token = await confirmFirebaseSignupCode(challenge.current, otp);
            verifiedCode.current = { code: otp, token };
          }
          proof = { firebaseIdToken: verifiedCode.current.token };
        }
        auth = await authApi.register(phone, name, password, proof);
      } else if (loginMethod === "password") {
        auth = await authApi.login(phone, { password });
      } else {
        auth = await authApi.login(phone, { otp });
      }
      login(auth);
      navigate("/discover");
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  };

  const needsOtp = mode === "register" || (mode === "login" && loginMethod === "otp");

  return (
    <div style={{ maxWidth: 440, margin: "24px auto" }}>
      <Panel title={mode === "register" ? "Create your family account" : "Welcome back"}>
        <div className="row" style={{ marginBottom: 14, background: "var(--cloud)", borderRadius: 12, padding: 4 }}>
          <button className={`tab ${mode === "login" ? "on" : ""}`} style={{ flex: 1 }} disabled={busy} onClick={() => setMode("login")}>
            Login
          </button>
          <button className={`tab ${mode === "register" ? "on" : ""}`} style={{ flex: 1 }} disabled={busy} onClick={() => setMode("register")}>
            Register
          </button>
        </div>

        {sessionExpired && !error && (
          <div className="alert">Your session has expired. Please log in again.</div>
        )}
        <Alert>{error}</Alert>

        <Field
          label="Mobile number"
          value={phone}
          onChange={(value) => {
            resetOtp();
            setError("");
            setPhone(value);
          }}
          disabled={busy}
          inputMode="numeric"
          maxLength={10}
          hint="10-digit Indian mobile"
        />

        {mode === "register" && (
          <Field label="Your name" value={name} onChange={setName} />
        )}

        {(mode === "register" || loginMethod === "password") && (
          <Field
            label="Password"
            type="password"
            value={password}
            onChange={setPassword}
            hint={mode === "register" ? "8+ characters" : undefined}
          />
        )}

        {FIREBASE_SIGNUP_CONFIG && <div ref={captcha} />}

        {needsOtp && (
          <>
            {!otpSent ? (
              <Button variant="o" block onClick={sendOtp} disabled={busy || !/^[6-9]\d{9}$/.test(phone)}>
                Send OTP
              </Button>
            ) : (
              <>
                <Field label="Enter OTP" value={otp} onChange={setOtp} inputMode="numeric" maxLength={6} />
                {firebaseSignup && (
                  <Button variant="o" onClick={sendOtp} disabled={busy}>Resend code</Button>
                )}
                {devOtp && <div className="fmsg ok">Dev OTP: {devOtp}</div>}
              </>
            )}
          </>
        )}

        <div className="mt">
          <Button
            variant="g"
            block
            onClick={submit}
            disabled={busy || (needsOtp && !otpSent) || (firebaseSignup &&
              (!/^\d{6}$/.test(otp) || !name.trim() || password.length < 8))}
          >
            {mode === "register" ? "Create account" : "Log in"}
          </Button>
        </div>
      </Panel>
    </div>
  );
}
