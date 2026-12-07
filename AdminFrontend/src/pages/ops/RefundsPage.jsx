import { useCallback, useEffect, useState } from "react";
import { Alert, Badge, Button, Empty, Field, Modal, Panel, Spinner } from "../../components/ui";
import { opsApi } from "../../api/endpoints";

// Refunds & exceptions — Operational Admin (gap analysis #6).
//
// Three queues, all money that StageX owes back or must reconcile, none of
// which moves money automatically:
//
//   1. Registration refunds: paid registrations cancelled by the family or by
//      Ops. Each owes what was captured; Ops refunds it by hand and records the
//      Razorpay refund id (or offline receipt). The family sees the same state.
//   2. Payment exceptions: money captured that could not become a purchase
//      (second capture, capture after cancellation or expiry). Searchable by
//      phone, order or payment id.
//   3. Duplicate entries: a person entered twice in one category before the
//      uniqueness rule existed. Ops cancels the extra registration here.
//
// Cancellation requests that reach support (client Cancellation & Refund
// Policy §4) are recorded here for a registration or a seat booking. The
// refund follows the policy, never Ops' discretion: a customer request is
// judged on when the family ORIGINALLY submitted it (48 hours from successful
// payment, inclusive), not on when Ops reviews it; an organizer cancellation
// (§7) or a statutory obligation refunds in full. Ops previews the server's
// decision before confirming. Failed and duplicate transactions are not
// cancellations: they stay in the payment-exception queue (§6).

const money = (n) => "₹" + Number(n || 0).toLocaleString("en-IN", { maximumFractionDigits: 2 });
const when = (d) => (d ? new Date(d).toLocaleString("en-IN", { dateStyle: "medium", timeStyle: "short", timeZone: "Asia/Kolkata" }) : "—");

const opts = (pairs) => pairs.map(([value, label]) => ({ value, label }));
// Must match the participant API's reason sets (registrations, tickets).
const REASONS = {
  registrations: opts([
    ["change_of_plan", "Change of plan"],
    ["unable_to_attend", "Unable to attend"],
    ["health_or_travel", "Health or travel issue"],
    ["duplicate_registration", "Registered twice by mistake"],
    ["other", "Other"],
  ]),
  bookings: opts([
    ["change_of_plan", "Change of plan"],
    ["unable_to_attend", "Unable to attend"],
    ["wrong_seats", "Booked the wrong seats"],
    ["duplicate_booking", "Booked twice by mistake"],
    ["travel_issue", "Travel issue"],
    ["other", "Other"],
  ]),
};
const BASES = opts([
  ["customer_request", "Customer request (48-hour rule)"],
  ["organizer_cancellation", "Cancelled by IIG StageX (full refund, §7)"],
  ["statutory", "Required by law (full refund; record the ground)"],
]);
const CHANNELS = opts([["email", "Email"], ["phone", "Phone"], ["other", "Other"]]);
const BASIS_LABEL = { customer_request: "customer request", organizer_cancellation: "organizer cancellation", statutory: "statutory" };

// datetime-local gives wall-clock time with no zone; support records it in
// IST, so it is sent as RFC 3339 with +05:30.
const istToRFC3339 = (v) => (v ? `${v.length === 16 ? `${v}:00` : v}+05:30` : "");

const newCancel = (target = "registrations", id = "", reason = "") => ({
  kind: "cancel", target, id, reason, note: "", basis: "customer_request", channel: "email", requestedAt: "", preview: null,
});

export default function RefundsPage() {
  const [refunds, setRefunds] = useState([]);
  const [exceptions, setExceptions] = useState([]);
  const [conflicts, setConflicts] = useState([]);
  const [refundFilter, setRefundFilter] = useState("pending_offline");
  const [exceptionFilter, setExceptionFilter] = useState("refund_due");
  const [q, setQ] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  // One dialog at a time: { kind: "refund"|"exception"|"cancel", row, ... }
  const [dialog, setDialog] = useState(null);

  const load = useCallback(async () => {
    setError("");
    try {
      const [r, x, c] = await Promise.all([
        opsApi.registrationRefunds(refundFilter, q.trim()),
        opsApi.paymentExceptions(exceptionFilter, q.trim()),
        opsApi.registrationConflicts(),
      ]);
      setRefunds(r || []);
      setExceptions(x || []);
      setConflicts(c || []);
    } catch (e) {
      setError(e.message);
    } finally {
      setLoading(false);
    }
  }, [refundFilter, exceptionFilter, q]);

  useEffect(() => { load(); }, [refundFilter, exceptionFilter]); // eslint-disable-line react-hooks/exhaustive-deps

  const save = async () => {
    setBusy(true);
    setError("");
    try {
      const d = dialog;
      if (d.kind === "refund") {
        await opsApi.recordRegistrationRefund(d.row.registrationId, { status: d.status, refundRef: d.ref, note: d.note });
        setNotice(d.status === "completed" ? "Refund recorded." : "Refund reopened.");
      } else if (d.kind === "exception") {
        await opsApi.resolvePaymentException(d.row.id, { status: d.status, refundRef: d.ref, note: d.note });
        setNotice("Payment exception updated.");
      } else {
        const body = { reason: d.reason, note: d.note, basis: d.basis, channel: d.channel, requestedAt: istToRFC3339(d.requestedAt) };
        if (!d.preview) {
          // Step 1: the server decides and writes nothing; Ops reads it first.
          const preview = await opsApi.cancelPurchase(d.target, d.id.trim(), body, true);
          setDialog({ ...d, preview });
          return;
        }
        const res = await opsApi.cancelPurchase(d.target, d.id.trim(), body);
        const what = d.target === "bookings" ? "Booking cancelled and its seats released" : "Registration cancelled";
        const queue = d.target === "bookings" ? "Ticket Sales" : "the refund queue below";
        setNotice(res.refundStatus === "pending_offline"
          ? `${what}; full refund of ${money(res.refundAmount)} approved and due in ${queue}. Initiate it to the original payment method and record the reference.`
          : `${what}; no refund: ${res.decision}`);
      }
      setDialog(null);
      await load();
    } catch (e) {
      setError(e.message);
    } finally {
      setBusy(false);
    }
  };

  if (loading) return <Spinner />;

  const search = (
    <div className="row" style={{ gap: 8, alignItems: "flex-end" }}>
      <div style={{ width: 260 }}>
        <Field label="Phone, order, payment or registration id" value={q} onChange={setQ} />
      </div>
      <Button size="sm" onClick={load}>Search</Button>
      {q && <Button variant="o" size="sm" onClick={() => { setQ(""); setTimeout(load, 0); }}>Clear</Button>}
    </div>
  );

  return (
    <>
      <div className="row spread mb">
        <div>
          <h1 style={{ color: "var(--navy)", fontSize: "1.45rem" }}>Refunds & Exceptions</h1>
          <p className="muted" style={{ fontSize: ".85rem" }}>
            Money owed back to families under the Cancellation &amp; Refund Policy. Verify the transaction, initiate
            the refund to the original payment method in the Razorpay Dashboard, then record its reference here:
            the family sees it as initiated.
          </p>
        </div>
        <Button variant="o" onClick={() => setDialog(newCancel())}>
          Record a cancellation request…
        </Button>
      </div>
      <Alert>{error}</Alert>
      {notice && <Alert tone="ok">{notice}</Alert>}
      <div className="mb">{search}</div>

      <Panel
        title={`Registration refunds (${refunds.length})`}
        actions={
          <select value={refundFilter} onChange={(e) => setRefundFilter(e.target.value)}>
            <option value="pending_offline">Due</option>
            <option value="completed">Initiated</option>
            <option value="">All</option>
          </select>
        }
      >
        {refunds.length === 0 ? <Empty>Nothing here.</Empty> : (
          <table>
            <thead>
              <tr><th>Registration</th><th>Event</th><th>Family</th><th>Cancelled</th><th>Policy decision</th><th>Original charge</th><th>Refund</th><th style={{ textAlign: "right" }}>Actions</th></tr>
            </thead>
            <tbody>
              {refunds.map((r) => (
                <tr key={r.registrationId}>
                  <td><code style={{ fontSize: ".7rem" }}>{r.registrationId.slice(0, 8)}</code></td>
                  <td>{r.eventName}</td>
                  <td>{r.familyName || "—"}<br /><span className="muted" style={{ fontSize: ".72rem" }}>{r.phone}</span></td>
                  <td>
                    {when(r.cancelledAt)}<br />
                    <span className="muted" style={{ fontSize: ".7rem" }}>
                      {r.cancelReason.replace(/_/g, " ")} · by {r.cancelledBy}{r.cancelNote ? ` · “${r.cancelNote}”` : ""}
                    </span>
                  </td>
                  <td style={{ fontSize: ".72rem", maxWidth: 260 }}>
                    {r.refundBasis ? (
                      <>
                        <b>{BASIS_LABEL[r.refundBasis] || r.refundBasis}</b>
                        {r.requestChannel && ` · ${r.requestChannel.replace(/_/g, " ")}`}<br />
                        <span className="muted">paid {when(r.paidAt)} · asked {when(r.requestedAt)}</span><br />
                        <span className="muted">{r.refundDecision}</span>
                      </>
                    ) : <span className="muted">before the refund policy</span>}
                  </td>
                  <td style={{ fontSize: ".72rem" }}>
                    {r.provider || "—"}<br />
                    {r.orderRef && <span className="muted">{r.orderRef}<br /></span>}
                    {r.paymentId && <span className="muted">{r.paymentId}</span>}
                  </td>
                  <td>
                    {r.refundStatus === "pending_offline"
                      ? <Badge tone="err">{money(r.refundAmount)} due</Badge>
                      : <Badge tone="open">{money(r.refundAmount)} initiated</Badge>}
                    {r.refundRef && <><br /><span className="muted" style={{ fontSize: ".7rem" }}>{r.refundRef} · {r.refundedBy}</span></>}
                  </td>
                  <td style={{ textAlign: "right" }}>
                    {r.refundStatus === "pending_offline" ? (
                      <Button size="sm" disabled={busy}
                        onClick={() => setDialog({ kind: "refund", row: r, status: "completed", ref: "", note: "" })}>
                        Refund initiated
                      </Button>
                    ) : (
                      <Button variant="o" size="sm" disabled={busy}
                        onClick={() => setDialog({ kind: "refund", row: r, status: "pending_offline", ref: "", note: "" })}>
                        Reopen
                      </Button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Panel>

      <Panel
        title={`Payment exceptions (${exceptions.length})`}
        actions={
          <select value={exceptionFilter} onChange={(e) => setExceptionFilter(e.target.value)}>
            <option value="refund_due">Refund due</option>
            <option value="refunded">Refunded</option>
            <option value="resolved">Closed without refund</option>
            <option value="">All</option>
          </select>
        }
      >
        <p className="muted mb" style={{ fontSize: ".75rem" }}>
          Failed, duplicate or unauthorised transactions (policy §6). Refund on verification under the gateway's
          procedure and applicable law; the 48-hour request window does not apply to them.
        </p>
        {exceptions.length === 0 ? <Empty>Nothing here.</Empty> : (
          <table>
            <thead>
              <tr><th>Purchase</th><th>Event</th><th>Family</th><th>Gateway</th><th>Amount</th><th>Reason</th><th>Status</th><th style={{ textAlign: "right" }}>Actions</th></tr>
            </thead>
            <tbody>
              {exceptions.map((x) => (
                <tr key={x.id}>
                  <td>{x.purchaseKind}<br /><code style={{ fontSize: ".7rem" }}>{x.purchaseRef.slice(0, 12)}</code></td>
                  <td>{x.eventName || "—"}</td>
                  <td>{x.familyName || "—"}<br /><span className="muted" style={{ fontSize: ".72rem" }}>{x.phone}</span></td>
                  <td style={{ fontSize: ".72rem" }}>{x.orderRef}<br /><span className="muted">{x.paymentId}</span></td>
                  <td>{money(x.amount)}</td>
                  <td style={{ fontSize: ".75rem" }}>{x.reason.replace(/_/g, " ")}<br /><span className="muted">{when(x.createdAt)}</span></td>
                  <td>
                    <Badge tone={x.status === "refund_due" ? "err" : "open"}>{x.status.replace(/_/g, " ")}</Badge>
                    {(x.refundRef || x.resolutionNote) && (
                      <><br /><span className="muted" style={{ fontSize: ".7rem" }}>{x.refundRef || x.resolutionNote}</span></>
                    )}
                  </td>
                  <td style={{ textAlign: "right" }}>
                    {x.status === "refund_due" ? (
                      <div className="rowact" style={{ justifyContent: "flex-end" }}>
                        <Button size="sm" disabled={busy}
                          onClick={() => setDialog({ kind: "exception", row: x, status: "refunded", ref: "", note: "" })}>
                          Mark refunded
                        </Button>
                        <Button variant="o" size="sm" disabled={busy}
                          onClick={() => setDialog({ kind: "exception", row: x, status: "resolved", ref: "", note: "" })}>
                          Close
                        </Button>
                      </div>
                    ) : (
                      <Button variant="o" size="sm" disabled={busy}
                        onClick={() => setDialog({ kind: "exception", row: x, status: "refund_due", ref: "", note: "" })}>
                        Reopen
                      </Button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Panel>

      <Panel title={`Duplicate entries (${conflicts.length})`}>
        {conflicts.length === 0 ? (
          <Empty>No person is entered twice in the same category.</Empty>
        ) : (
          <table>
            <thead>
              <tr><th>Event</th><th>Participant</th><th>Category</th><th>Registrations</th></tr>
            </thead>
            <tbody>
              {conflicts.map((c, i) => (
                <tr key={i}>
                  <td>{c.eventName}</td>
                  <td>{c.personName}<br /><span className="muted" style={{ fontSize: ".72rem" }}>{c.phone}</span></td>
                  <td>{c.categoryName}</td>
                  <td>
                    {c.registrationIds.map((id, j) => (
                      <div key={id} className="row" style={{ gap: 6, alignItems: "center", marginBottom: 4 }}>
                        <code style={{ fontSize: ".7rem" }}>{id.slice(0, 8)}</code>
                        <Badge tone={c.statuses[j] === "paid" ? "open" : "pending"}>{c.statuses[j]}</Badge>
                        {c.statuses[j] === "paid" && j > 0 && (
                          <Button variant="o" size="sm" disabled={busy}
                            onClick={() => setDialog(newCancel("registrations", id, "duplicate_registration"))}>
                            Cancel this one
                          </Button>
                        )}
                      </div>
                    ))}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </Panel>

      {dialog && (
        <Modal
          title={
            dialog.kind === "cancel" ? "Record a cancellation request"
              : dialog.status === "completed" || dialog.status === "refunded" ? `Record refund of ${money(dialog.row.refundAmount ?? dialog.row.amount)}`
              : dialog.status === "resolved" ? "Close without refund" : "Reopen"
          }
          onClose={() => !busy && setDialog(null)}
          footer={
            <>
              <Button variant="o" onClick={() => setDialog(null)} disabled={busy}>Back</Button>
              <Button onClick={save} disabled={busy}>
                {busy ? "Saving…" : dialog.kind !== "cancel" ? "Save" : dialog.preview ? "Confirm cancellation" : "Preview decision"}
              </Button>
            </>
          }
        >
          {dialog.kind === "cancel" ? (() => {
            // Any edit invalidates the preview, so what is confirmed is always
            // what was last decided.
            const set = (patch) => setDialog({ ...dialog, ...patch, preview: null });
            const p = dialog.preview;
            return (
              <>
                <p className="muted mb" style={{ fontSize: ".8rem" }}>
                  For a request that reached support (policy §4: name, registered email and mobile, transaction
                  id, date and amount, reason). Verify the transaction first. A customer request is judged on
                  when it was <b>originally submitted</b>, not today. Failed or duplicate payments are not
                  cancellations: resolve them under Payment exceptions.
                </p>
                <Field as="select" label="Purchase" value={dialog.target}
                  options={opts([["registrations", "Registration"], ["bookings", "Seat booking"]])}
                  onChange={(v) => set({ target: v, reason: "" })} />
                <Field label={dialog.target === "bookings" ? "Booking reference (SX-…) or id" : "Registration id"}
                  value={dialog.id} onChange={(v) => set({ id: v })} />
                <Field as="select" label="Basis" value={dialog.basis} options={BASES} onChange={(v) => set({ basis: v })} />
                {dialog.basis === "customer_request" && (
                  <>
                    <Field as="select" label="Request received by" value={dialog.channel} options={CHANNELS}
                      onChange={(v) => set({ channel: v })} />
                    <Field type="datetime-local" step="1" label="Originally submitted at (IST)" value={dialog.requestedAt}
                      onChange={(v) => set({ requestedAt: v })} />
                  </>
                )}
                <Field as="select" label="Reason" value={dialog.reason} options={REASONS[dialog.target]}
                  onChange={(v) => set({ reason: v })} />
                <Field
                  label={dialog.basis === "statutory" ? "Legal ground (required)" : dialog.reason === "other" ? "Note (required)" : "Note"}
                  value={dialog.note} onChange={(v) => set({ note: v })} />
                {p && (
                  <Alert tone={p.refundable ? "ok" : undefined}>
                    <b>{p.refundStatus === "pending_offline" ? `Full refund of ${money(p.refundAmount)}` : "No refund"}</b>
                    {" · "}{p.decision}
                    {p.deadline && <><br />Window closed {when(p.deadline)} IST · requested {when(p.requestedAt)} IST</>}
                    <br />Confirming cancels the {dialog.target === "bookings" ? "booking and releases its seats" : "registration and releases its places"}.
                  </Alert>
                )}
              </>
            );
          })() : (
            <>
              {(dialog.status === "completed" || dialog.status === "refunded") && (
                <Field label="Razorpay refund id or offline receipt no." value={dialog.ref}
                  onChange={(v) => setDialog({ ...dialog, ref: v })} />
              )}
              <Field label={dialog.status === "resolved" ? "Why no refund (required)" : "Note"} value={dialog.note}
                onChange={(v) => setDialog({ ...dialog, note: v })} />
            </>
          )}
        </Modal>
      )}
    </>
  );
}
