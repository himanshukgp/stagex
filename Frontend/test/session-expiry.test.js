import assert from "node:assert/strict";
import { test } from "node:test";
import { createServer } from "vite";

// Gap analysis #1: an expired or revoked token used to leave the family
// "signed in" while every call failed. Now a 401 on an authenticated call
// clears the session and tells the app; a wrong password does not.
test("a 401 on an authenticated call ends the session; a failed login does not", async (t) => {
  const vite = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom" });
  t.after(() => vite.close());
  const { request, isSessionExpiry, SESSION_EXPIRED_EVENT } = await vite.ssrLoadModule("/src/api/client.js");
  const { TOKEN_STORAGE_KEY } = await vite.ssrLoadModule("/src/config/index.js");

  const store = new Map();
  const restore = [];
  for (const [name, value] of [
    ["localStorage", { getItem: (k) => store.get(k) ?? null, setItem: (k, v) => store.set(k, v), removeItem: (k) => store.delete(k) }],
    ["window", new EventTarget()],
  ]) {
    const original = Object.getOwnPropertyDescriptor(global, name);
    Object.defineProperty(global, name, { configurable: true, value });
    restore.push(() => (original ? Object.defineProperty(global, name, original) : delete global[name]));
  }
  t.after(() => restore.forEach((r) => r()));
  let expiredEvents = 0;
  window.addEventListener(SESSION_EXPIRED_EVENT, () => expiredEvents++);
  t.mock.method(global, "fetch", async () =>
    Response.json({ error: { code: "unauthorized", message: "invalid credentials" } }, { status: 401 }));

  // Authenticated call rejected: session cleared, app notified, clear message.
  store.set(TOKEN_STORAGE_KEY, "stale");
  await assert.rejects(request("/api/my/events"), (e) => e.code === "session_expired" && e.status === 401);
  assert.equal(store.has(TOKEN_STORAGE_KEY), false);
  assert.equal(expiredEvents, 1);

  // Wrong password with a token still stored: the server's message, nothing cleared.
  store.set(TOKEN_STORAGE_KEY, "still-good");
  await assert.rejects(request("/api/auth/login", { method: "POST", body: {} }), (e) => e.message === "invalid credentials");
  assert.equal(store.get(TOKEN_STORAGE_KEY), "still-good");
  assert.equal(expiredEvents, 1);

  // Signed-out call: no session to end.
  store.clear();
  await assert.rejects(request("/api/my/events"), (e) => e.code === "unauthorized");
  assert.equal(expiredEvents, 1);

  assert.equal(isSessionExpiry("/api/people", 403, true), false, "403 is a permission error, not expiry");
});
