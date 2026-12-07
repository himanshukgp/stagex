import assert from "node:assert/strict";
import { test } from "node:test";
import { createServer } from "vite";

test("registration and ticket requests send the proof to the correct verification endpoint", async (t) => {
  const vite = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom" });
  t.after(() => vite.close());
  const { paymentsApi, ticketsApi } = await vite.ssrLoadModule("/src/api/endpoints.js");
  const requests = [];
  t.mock.method(global, "fetch", async (url, options) => {
    requests.push({ url: new URL(url).pathname, method: options.method, body: JSON.parse(options.body) });
    return Response.json({ data: { status: "ok" } });
  });
  const originalStorage = Object.getOwnPropertyDescriptor(global, "localStorage");
  Object.defineProperty(global, "localStorage", { configurable: true, value: { getItem() { return null; } } });
  t.after(() => {
    if (originalStorage) Object.defineProperty(global, "localStorage", originalStorage);
    else delete global.localStorage;
  });

  const proof = { razorpayOrderId: "order_r", razorpayPaymentId: "payment", razorpaySignature: "signed" };
  await paymentsApi.verify("registration", "order_r", proof);
  await ticketsApi.confirm("ticket", "order_t", { ...proof, razorpayOrderId: "order_t" });
  await paymentsApi.verify("free_registration", "free_r", {});
  await ticketsApi.confirm("free_ticket", "free_t", {});
  await paymentsApi.confirm("demo_registration", false);
  await ticketsApi.confirm("demo_ticket", "demo_t", { success: false });

  assert.deepEqual(requests, [
    { url: "/api/payments/verify", method: "POST", body: { registrationId: "registration", ...proof } },
    { url: "/api/tickets/bookings/ticket/confirm", method: "POST", body: { providerRef: "order_t", ...proof, razorpayOrderId: "order_t" } },
    { url: "/api/payments/verify", method: "POST", body: { registrationId: "free_registration", razorpayOrderId: "free_r" } },
    { url: "/api/tickets/bookings/free_ticket/confirm", method: "POST", body: { providerRef: "free_t" } },
    { url: "/api/payments/confirm", method: "POST", body: { registrationId: "demo_registration", success: false } },
    { url: "/api/tickets/bookings/demo_ticket/confirm", method: "POST", body: { providerRef: "demo_t", success: false } },
  ]);
});

test("review pricing and the sales status use their own read-only endpoints", async (t) => {
  const vite = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom" });
  t.after(() => vite.close());
  const { paymentsApi, registrationsApi, ticketsApi } = await vite.ssrLoadModule("/src/api/endpoints.js");
  const requests = [];
  t.mock.method(global, "fetch", async (url, options) => {
    requests.push({ url: new URL(url).pathname, method: options.method || "GET", body: options.body && JSON.parse(options.body) });
    return Response.json({ data: {} });
  });
  const originalStorage = Object.getOwnPropertyDescriptor(global, "localStorage");
  Object.defineProperty(global, "localStorage", { configurable: true, value: { getItem() { return null; } } });
  t.after(() => {
    if (originalStorage) Object.defineProperty(global, "localStorage", originalStorage);
    else delete global.localStorage;
  });

  const draft = { eventId: "e", couponCode: "", entries: [{ personId: "p", eventCategoryId: "c" }] };
  await paymentsApi.status();
  await registrationsApi.quote(draft);
  await ticketsApi.quoteSeats("e", ["s1"], "FLAT100");

  assert.deepEqual(requests, [
    { url: "/api/payments/status", method: "GET", body: undefined },
    { url: "/api/registrations/quote", method: "POST", body: draft },
    { url: "/api/tickets/quote", method: "POST", body: { eventId: "e", seatIds: ["s1"], couponCode: "FLAT100" } },
  ]);
});
