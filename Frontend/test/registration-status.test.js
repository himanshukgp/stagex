import assert from "node:assert/strict";
import { test } from "node:test";
import { describeRegistration, resumeDraft, refundWindowText, REFUND_POLICY_PATH } from "../src/utils/registrationStatus.js";

const base = { registrationId: "r1", eventId: "e1", total: 2, entries: [{ personId: "p1", eventCategoryId: "c1", personName: "A" }] };

test("an unpaid draft never reads as paid and can be resumed or discarded", () => {
  const v = describeRegistration({ ...base, status: "pending", expiresAt: "2026-12-07T10:15:00Z" });
  assert.equal(v.label, "Awaiting payment");
  assert.doesNotMatch(v.amount, /Paid/);
  assert.match(v.amount, /₹2 due · places held until/);
  assert.equal(v.canResume, true);
  assert.equal(v.resumeLabel, "Complete payment");
  assert.equal(v.canDiscard, true);
});

test("expired, paid and cancelled are worded from the server state", () => {
  const expired = describeRegistration({ ...base, status: "expired" });
  assert.equal(expired.label, "Expired");
  assert.equal(expired.resumeLabel, "Register again");
  assert.match(expired.amount, /not paid/);

  const paid = describeRegistration({ ...base, status: "paid" });
  assert.equal(paid.amount, "Paid ₹2");
  assert.equal(paid.canResume, false);
  assert.equal(paid.canDiscard, false);

  const cancelled = describeRegistration({ ...base, status: "cancelled" });
  assert.equal(cancelled.label, "Cancelled");
  assert.equal(cancelled.canResume, false);
});

test("cancellation is offered only when the server allows it, and the refund reads as Ops recorded it", () => {
  assert.equal(describeRegistration({ ...base, status: "paid", canCancel: true }).canCancel, true);
  const late = describeRegistration({ ...base, status: "paid", canCancel: false, cannotCancelWhy: "the event has started" });
  assert.equal(late.canCancel, false);
  assert.equal(late.cannotCancelWhy, "the event has started");
  // A draft never offers cancellation even if a field says so.
  assert.equal(describeRegistration({ ...base, status: "pending", canCancel: true }).canCancel, false);

  const cancel = { cancelledBy: "family", reasonLabel: "Change of plan", refundAmount: 2 };
  // Client policy §5: approved, then initiated to the original payment method.
  const owed = describeRegistration({ ...base, status: "cancelled", cancellation: { ...cancel, refundStatus: "pending_offline" } });
  assert.match(owed.refund, /You cancelled \(Change of plan\)\. Full refund of ₹2 approved; it will be initiated to your original payment method/);
  const done = describeRegistration({ ...base, status: "cancelled", cancellation: { ...cancel, cancelledBy: "ops", refundStatus: "completed", refundRef: "rfnd_9" } });
  assert.match(done.refund, /Cancelled by StageX.*Refund of ₹2 initiated to your original payment method · ref rfnd_9/);
  assert.doesNotMatch(done.refund, /offline|within \d+ days/);
  // A support request decided outside the window says why there is no refund.
  const lateRequest = describeRegistration({ ...base, status: "cancelled", cancellation: {
    cancelledBy: "ops", reasonLabel: "Unable to attend", refundStatus: "not_applicable",
    decision: "Requested 60h 00m after payment, after the 48-hour refund window." } });
  assert.match(lateRequest.refund, /No refund: Requested 60h 00m after payment/);
  assert.equal(describeRegistration({ ...base, status: "paid" }).refund, "");
});

test("the refund deadline is stated in IST and only when the server gave one", () => {
  // 2026-12-09T12:00:00Z is 17:30 IST.
  assert.match(refundWindowText("2026-12-09T12:00:00Z"), /9 Dec.*05:30 pm IST \(48 hours from payment\)/i);
  assert.equal(refundWindowText(undefined), "");
  assert.equal(REFUND_POLICY_PATH, "/policies/cancellation-refunds");
});

test("resume resubmits exactly the listed selection and coupon", () => {
  assert.deepEqual(resumeDraft({ ...base, status: "pending", couponCode: "FLAT1" }), {
    eventId: "e1", couponCode: "FLAT1", entries: [{ personId: "p1", eventCategoryId: "c1" }],
  });
});
