// How a family's registration is presented in My Events (gap analysis A2, #4).
//
// The server reports the real state: "pending" is an unpaid draft that keeps
// its places until expiresAt, "expired" is a draft whose deadline passed,
// "paid" and "cancelled" are final. Discarded drafts are never listed. Nothing
// here decides a state; it only words what the API said, so an unpaid draft
// can never again read as "Paid".

const VIEWS = {
  pending: { label: "Awaiting payment", tone: "pending" },
  held: { label: "Awaiting payment", tone: "pending" }, // legacy mock retry
  expired: { label: "Expired", tone: "done" },
  paid: { label: "Paid", tone: "open" },
  cancelled: { label: "Cancelled", tone: "done" },
};

function clock(iso) {
  return new Date(iso).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

/**
 * describeRegistration turns one /api/my/events item into display text and
 * the actions it allows.
 * @returns {{label, tone, amount, canResume, canDiscard, resumeLabel}}
 */
export function describeRegistration(r) {
  const view = VIEWS[r.status] || { label: r.status, tone: "purple" };
  const draft = r.status === "pending" || r.status === "held";
  let amount;
  if (r.status === "paid") amount = `Paid ₹${r.total}`;
  else if (draft) amount = `₹${r.total} due${r.expiresAt ? ` · places held until ${clock(r.expiresAt)}` : ""}`;
  else if (r.status === "expired") amount = `₹${r.total} not paid · places released`;
  else amount = `₹${r.total}`;
  return {
    ...view,
    amount,
    refund: describeRefund(r.cancellation),
    // Decided by the server (cut-off, paid status); only rendered here.
    canCancel: r.status === "paid" && !!r.canCancel,
    cannotCancelWhy: r.status === "paid" && !r.canCancel ? r.cannotCancelWhy || "" : "",
    // An expired draft can be started again with the same selection; the
    // server re-checks eligibility and capacity as for any new registration.
    canResume: draft || r.status === "expired",
    resumeLabel: draft ? "Complete payment" : "Register again",
    canDiscard: draft || r.status === "expired",
  };
}

/**
 * describeRefund words a cancelled registration's refund, exactly as Ops last
 * recorded it: owed until Ops marks it refunded with a reference.
 * @returns {string} "" when there is nothing to say
 */
export function describeRefund(c) {
  if (!c) return "";
  const who = c.cancelledBy === "family" ? "You cancelled" : "Cancelled by StageX";
  const why = c.reasonLabel ? ` (${c.reasonLabel})` : "";
  // Client policy §5: initiated through the original payment method, the
  // family notified on initiation; no fixed settlement time is promised.
  if (c.refundStatus === "pending_offline")
    return `${who}${why}. Full refund of ₹${c.refundAmount} approved; it will be initiated to your original payment method after verification.`;
  if (c.refundStatus === "completed")
    return `${who}${why}. Refund of ₹${c.refundAmount} initiated to your original payment method${c.refundRef ? ` · ref ${c.refundRef}` : ""}. Your bank or payment provider decides when it arrives.`;
  if (c.decision) return `${who}${why}. No refund: ${c.decision}`;
  return `${who}${why}. No payment was taken, so no refund is due.`;
}

/** The public Cancellation & Refund Policy page. */
export const REFUND_POLICY_PATH = "/policies/cancellation-refunds";

/**
 * refundWindowText states a purchase's self-service refund deadline (48 hours
 * from successful payment under the client policy), in IST. The server
 * decides; this only words its refundDeadline.
 * @returns {string} "" when the server gave no deadline
 */
export function refundWindowText(deadline) {
  if (!deadline) return "";
  const at = new Date(deadline).toLocaleString("en-IN", {
    timeZone: "Asia/Kolkata", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit",
  });
  return `Full refund if you cancel by ${at} IST (48 hours from payment).`;
}

/**
 * resumeDraft is the selection to send back to POST /api/registrations. For a
 * live draft the server answers with the same draft and its open order.
 */
export function resumeDraft(r) {
  return {
    eventId: r.eventId,
    couponCode: r.couponCode || "",
    entries: r.entries.map((en) => ({ personId: en.personId, eventCategoryId: en.eventCategoryId })),
  };
}
