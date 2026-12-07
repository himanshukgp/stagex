import assert from "node:assert/strict";
import { test } from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

test("payment actions expose the current mode and verification retry", async (t) => {
  const vite = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom" });
  t.after(() => vite.close());
  const { default: PaymentActions, SalesClosedNotice } = await vite.ssrLoadModule("/src/components/PaymentActions.jsx");
  const render = (provider, extra = {}) => renderToStaticMarkup(createElement(PaymentActions, {
    order: { provider, mode: "test", amountPaise: 245 }, ...extra,
  }));
  const razorpay = render("razorpay");
  assert.match(razorpay, /Razorpay test/i);
  assert.match(razorpay, /Pay ₹2.45 in test mode/);
  assert.doesNotMatch(razorpay, /simulate|complete demo/i);
  assert.match(render("mock"), /Complete demo payment/i);
  assert.doesNotMatch(render("mock"), /Simulate failure/i);
  assert.match(render("free", { order: { provider: "free", amountPaise: 0 } }), /confirm for free/i);
  assert.match(render("razorpay", { awaitingVerification: true }), /retry verification/i);
  assert.doesNotMatch(render("other"), /Pay ₹|complete demo/i);

  // Live orders never claim to be a test, and say the charge is real.
  const live = render("razorpay", { order: { provider: "razorpay", mode: "live", amountPaise: 245 } });
  assert.match(live, /Pay ₹2.45</);
  assert.doesNotMatch(live, /test/i);

  // Every paying path states the 48-hour refund terms and links the policy
  // before money is taken; a free confirmation has nothing to refund.
  for (const html of [razorpay, live, render("mock"), render("razorpay", { order: null })]) {
    assert.match(html, /within 48 hours of successful payment for a full refund/);
    assert.match(html, /href="\/policies\/cancellation-refunds"/);
  }
  assert.doesNotMatch(render("free", { order: { provider: "free", amountPaise: 0 } }), /48 hours/);

  // Closed collections replace every payment control with the server's message.
  const closed = render("razorpay", { salesClosed: "Sales open soon." });
  assert.match(closed, /Sales open soon\./);
  assert.doesNotMatch(closed, /<button/);
  assert.match(renderToStaticMarkup(createElement(SalesClosedNotice, { message: "" })), /not open yet/i);
});
