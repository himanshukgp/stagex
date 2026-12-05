import assert from "node:assert/strict";
import { test } from "node:test";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";

test("payment actions expose the current mode and verification retry", async (t) => {
  const vite = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom" });
  t.after(() => vite.close());
  const { default: PaymentActions } = await vite.ssrLoadModule("/src/components/PaymentActions.jsx");
  const render = (provider, extra = {}) => renderToStaticMarkup(createElement(PaymentActions, {
    order: { provider, amountPaise: 245 }, ...extra,
  }));
  const razorpay = render("razorpay");
  assert.match(razorpay, /Razorpay test/i);
  assert.match(razorpay, /₹2.45/);
  assert.doesNotMatch(razorpay, /simulate|complete demo/i);
  assert.match(render("mock"), /Complete demo payment/i);
  assert.doesNotMatch(render("mock"), /Simulate failure/i);
  assert.match(render("free", { order: { provider: "free", amountPaise: 0 } }), /confirm for free/i);
  assert.match(render("razorpay", { awaitingVerification: true }), /retry verification/i);
  assert.doesNotMatch(render("other"), /Pay ₹|complete demo/i);
});
