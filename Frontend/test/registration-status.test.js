import assert from "node:assert/strict";
import { test } from "node:test";
import { describeRegistration, resumeDraft } from "../src/utils/registrationStatus.js";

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

test("resume resubmits exactly the listed selection and coupon", () => {
  assert.deepEqual(resumeDraft({ ...base, status: "pending", couponCode: "FLAT1" }), {
    eventId: "e1", couponCode: "FLAT1", entries: [{ personId: "p1", eventCategoryId: "c1" }],
  });
});
