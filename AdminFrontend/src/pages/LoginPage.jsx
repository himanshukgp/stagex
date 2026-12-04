import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { authApi } from "../api/endpoints";
import { useAuth } from "../context/AuthContext";
import { Button, Field, Alert } from "../components/ui";

// LoginPage authenticates an admin and routes them to their role's area.

export default function LoginPage() {
  const { login } = useAuth();
  const navigate = useNavigate();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    setError("");
    setBusy(true);
    try {
      const auth = await authApi.login(email, password);
      login(auth);
      navigate(auth.admin.role === "ops" ? "/ops" : "/event");
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="loginwrap">
      <div className="logincard">
        <div className="logo" style={{ marginBottom: 6 }}>
          <span className="mark">✦</span>
          <span>StageX<small>Admin Console</small></span>
        </div>
        <p className="muted mb" style={{ fontSize: ".85rem" }}>Sign in to your admin account.</p>

        <Alert>{error}</Alert>

        <Field label="Email" value={email} onChange={setEmail} type="email" />
        <Field label="Password" value={password} onChange={setPassword} type="password" />
        <Button block onClick={submit} disabled={busy || !email || !password}>Log in</Button>
      </div>
    </div>
  );
}
