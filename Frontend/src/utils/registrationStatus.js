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
    // An expired draft can be started again with the same selection; the
    // server re-checks eligibility and capacity as for any new registration.
    canResume: draft || r.status === "expired",
    resumeLabel: draft ? "Complete payment" : "Register again",
    canDiscard: draft || r.status === "expired",
  };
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
