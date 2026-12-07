import assert from "node:assert/strict";
import { afterEach, test } from "node:test";
import * as checkout from "../src/utils/checkout.js";

const registrationOrder = { provider: "razorpay", mode: "test", keyId: "rzp_test_fixture", orderRef: "order_registration", amountPaise: 200 };
const ticketOrder = { provider: "razorpay", mode: "test", keyId: "rzp_test_fixture", providerRef: "order_ticket", amountPaise: 12550 };

function installCheckout(open) {
  global.window = { Razorpay: class {
    constructor(options) { this.options = options; }
    on(event, handler) { assert.equal(event, "payment.failed"); this.fail = handler; }
    open() { open(this.options, this.fail); }
  } };
}

afterEach(() => {
  delete global.window;
  delete global.document;
});

for (const [flow, order, expectedRef, expectedAmount] of [
  ["registration", registrationOrder, "order_registration", 200],
  ["ticket", ticketOrder, "order_ticket", 12550],
]) {
  test(flow + " checkout verifies the signed callback for the exact server order and amount", async () => {
    installCheckout(options => {
      assert.equal(options.order_id, expectedRef);
      assert.equal(options.amount, expectedAmount);
      assert.equal(options.currency, "INR");
      assert.equal(options.key, "rzp_test_fixture");
      options.handler({ razorpay_order_id: expectedRef, razorpay_payment_id: "pay_fixture", razorpay_signature: "signature" });
      options.modal.ondismiss();
    });
    const session = checkout.createCheckout(order, "Test event");
    const result = await session.pay(async proof => {
      assert.deepEqual(proof, { razorpayOrderId: expectedRef, razorpayPaymentId: "pay_fixture", razorpaySignature: "signature" });
      return "verified by server";
    });
    assert.equal(result, "verified by server");
  });
}

test("checkout prefills the signed-in buyer's name and Indian mobile number", async () => {
  let seen;
  installCheckout(options => {
    seen = options.prefill;
    options.modal.ondismiss();
  });
  const session = checkout.createCheckout(registrationOrder, "Test", { displayName: "  Asha Rao ", phone: "9000000202" });
  await assert.rejects(session.pay(() => assert.fail("settled a dismissed checkout")), /closed/i);
  assert.deepEqual(seen, { name: "Asha Rao", contact: "+919000000202" });
});

test("prefill omits missing or invalid buyer details instead of guessing", () => {
  assert.deepEqual(checkout.buyerPrefill(undefined), {});
  assert.deepEqual(checkout.buyerPrefill({ displayName: "   ", phone: "12345" }), {});
  assert.deepEqual(checkout.buyerPrefill({ phone: "1234567890" }), {});
  assert.deepEqual(checkout.buyerPrefill({ displayName: "Ravi", phone: 9876543210 }), { name: "Ravi" });
});

test("dismissal or a failed checkout attempt never asks the server to settle", async () => {
  for (const close of [options => options.modal.ondismiss(), (_, fail) => fail({error: {description: "Declined"}})]) {
    installCheckout(close);
    const session = checkout.createCheckout(registrationOrder, "Test");
    let requests = 0;
    await assert.rejects(session.pay(() => requests++), /closed|declined/i);
    assert.equal(requests, 0);
  }
});

test("a duplicate click shares the checkout and verification retries reuse the signed callback", async () => {
  let opens = 0;
  installCheckout(options => {
    opens++;
    options.handler({ razorpay_order_id: "order_ticket", razorpay_payment_id: "p", razorpay_signature: "s" });
  });
  const session = checkout.createCheckout(ticketOrder, "Test");
  const submissions = [];
  const verify = async proof => {
    submissions.push(proof);
    if (submissions.length === 1) throw new Error("Network unavailable");
    return "confirmed";
  };
  const results = await Promise.allSettled([session.pay(verify), session.pay(verify)]);
  assert.deepEqual(results.map(result => result.status), ["rejected", "rejected"]);
  assert.equal(session.awaitingVerification, true);
  assert.equal(await session.pay(verify), "confirmed");
  assert.equal(opens, 1);
  assert.deepEqual(submissions, [{ razorpayOrderId: "order_ticket", razorpayPaymentId: "p", razorpaySignature: "s" }, submissions[0]]);
});

test("incomplete callbacks and callbacks for another order never reach verification", async () => {
  for (const callback of [
    { razorpay_order_id: "order_ticket", razorpay_payment_id: "pay" },
    { razorpay_order_id: "order_other", razorpay_payment_id: "pay", razorpay_signature: "sig" },
  ]) {
    installCheckout(options => options.handler(callback));
    const session = checkout.createCheckout(ticketOrder, "Test");
    await assert.rejects(session.pay(() => assert.fail("verified invalid callback")), /callback|details/i);
  }
});

test("only an explicit mock order accepts a simulated outcome", async () => {
  const mock = checkout.createCheckout({ ...registrationOrder, provider: "mock" }, "Test");
  for (const success of [true, false]) assert.deepEqual(await mock.pay(p => p, success), {success});
  await assert.rejects(mock.pay(() => assert.fail("implicit success")), /demo|mock/i);
  for (const provider of ["razorpay", "unknown", undefined]) {
    const session = checkout.createCheckout({ ...registrationOrder, provider }, "Test");
    await assert.rejects(session.pay(() => assert.fail("simulated a payment"), true), /provider|simulate|demo/i);
  }
});

test("free checkout verifies only an explicitly free, zero-value order", async () => {
  const free = checkout.createCheckout({ ...registrationOrder, provider: "free", amountPaise: 0 }, "Test");
  assert.deepEqual(await free.pay(p => p), {});
  const invalid = checkout.createCheckout({ ...registrationOrder, provider: "free" }, "Test");
  await assert.rejects(invalid.pay(() => assert.fail("confirmed a paid order for free")), /amount/i);
});

test("invalid Razorpay order configuration prevents checkout", async () => {
  for (const override of [
    { keyId: null }, { orderRef: "" }, { amountPaise: 2.5 },
    { mode: undefined },                                // the server must state the mode
    { mode: "sandbox" },
    { keyId: "rzp_live_fixture" },                      // live key on a test order
    { mode: "live" },                                   // test key on a live order
    { keyId: "rzp_test_" },
  ]) {
    installCheckout(() => assert.fail("opened Checkout for an invalid order"));
    const session = checkout.createCheckout({ ...registrationOrder, ...override }, "Test");
    await assert.rejects(session.pay(() => assert.fail("verified an invalid order")), /invalid Razorpay order/i);
  }
});

test("a live order opens Checkout only with a live key", async () => {
  let key;
  installCheckout(options => { key = options.key; options.modal.ondismiss(); });
  const session = checkout.createCheckout({ ...registrationOrder, mode: "live", keyId: "rzp_live_fixture" }, "Test");
  await assert.rejects(session.pay(() => assert.fail("settled a dismissed checkout")), /closed/i);
  assert.equal(key, "rzp_live_fixture");
});

test("a failed script load can be retried and simultaneous requests share a script", async () => {
  global.window = {};
  const scripts = [];
  global.document = { createElement: () => ({ remove() {} }), head: { appendChild: script => scripts.push(script) } };
  const first = checkout.loadRazorpay();
  const second = checkout.loadRazorpay();
  assert.equal(scripts.length, 1);
  assert.equal(scripts[0].src, "https://checkout.razorpay.com/v1/checkout.js");
  scripts[0].onerror();
  for (const request of [first, second]) await assert.rejects(request, /load/i);
  const retry = checkout.loadRazorpay();
  assert.equal(scripts.length, 2);
  global.window.Razorpay = class {};
  scripts[1].onload();
  assert.equal(await retry, global.window.Razorpay);
});
