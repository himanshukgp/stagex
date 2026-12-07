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
// Ops can also cancel any paid registration by id (no family cut-off applies),
// e.g. before removing a participant.

const money = (n) => "₹" + Number(n || 0).toLocaleString("en-IN", { maximumFractionDigits: 2 });
const when = (d) => (d ? new Date(d).toLocaleString("en-IN", { dateStyle: "medium", timeStyle: "short" }) : "—");

const REASONS = [
  ["change_of_plan", "Change of plan"],
  ["unable_to_attend", "Unable to attend"],
  ["health_or_travel", "Health or travel issue"],
  ["duplicate_registration", "Registered twice by mistake"],
  ["other", "Other"],
].map(([value, label]) => ({ value, label }));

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
        const res = await opsApi.cancelRegistration(d.id.trim(), d.reason, d.note);
        setNotice(res.refundStatus === "pending_offline"
          ? `Registration cancelled; ${money(res.refundAmount)} is now due back in the refund queue.`
          : "Registration cancelled; no payment was taken.");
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
            Money owed back to families. Refunds are made by hand in the Razorpay Dashboard (or offline);
            record each one here with its reference so both sides reconcile.
          </p>
        </div>
        <Button variant="o" onClick={() => setDialog({ kind: "cancel", id: "", reason: "", note: "" })}>
          Cancel a registration…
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
            <option value="completed">Refunded</option>
            <option value="">All</option>
          </select>
        }
      >
        {refunds.length === 0 ? <Empty>Nothing here.</Empty> : (
          <table>
            <thead>
              <tr><th>Registration</th><th>Event</th><th>Family</th><th>Cancelled</th><th>Original charge</th><th>Refund</th><th style={{ textAlign: "right" }}>Actions</th></tr>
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
                  <td style={{ fontSize: ".72rem" }}>
                    {r.provider || "—"}<br />
                    {r.orderRef && <span className="muted">{r.orderRef}<br /></span>}
                    {r.paymentId && <span className="muted">{r.paymentId}</span>}
                  </td>
                  <td>
                    {r.refundStatus === "pending_offline"
                      ? <Badge tone="err">{money(r.refundAmount)} due</Badge>
                      : <Badge tone="open">{money(r.refundAmount)} refunded</Badge>}
                    {r.refundRef && <><br /><span className="muted" style={{ fontSize: ".7rem" }}>{r.refundRef} · {r.refundedBy}</span></>}
                  </td>
                  <td style={{ textAlign: "right" }}>
                    {r.refundStatus === "pending_offline" ? (
                      <Button size="sm" disabled={busy}
                        onClick={() => setDialog({ kind: "refund", row: r, status: "completed", ref: "", note: "" })}>
                        Mark refunded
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
                            onClick={() => setDialog({ kind: "cancel", id, reason: "duplicate_registration", note: "" })}>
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
            dialog.kind === "cancel" ? "Cancel a paid registration"
              : dialog.status === "completed" || dialog.status === "refunded" ? `Record refund of ${money(dialog.row.refundAmount ?? dialog.row.amount)}`
              : dialog.status === "resolved" ? "Close without refund" : "Reopen"
          }
          onClose={() => !busy && setDialog(null)}
          footer={
            <>
              <Button variant="o" onClick={() => setDialog(null)} disabled={busy}>Back</Button>
              <Button onClick={save} disabled={busy}>{busy ? "Saving…" : "Save"}</Button>
            </>
          }
        >
          {dialog.kind === "cancel" ? (
            <>
              <p className="muted mb" style={{ fontSize: ".8rem" }}>
                Releases the places at once and puts what was captured in the refund queue. The family's
                cut-off does not apply to Ops. Unpaid drafts cannot be cancelled; they expire on their own.
              </p>
              <Field label="Registration id" value={dialog.id} onChange={(v) => setDialog({ ...dialog, id: v })} />
              <Field as="select" label="Reason" value={dialog.reason} options={REASONS}
                onChange={(v) => setDialog({ ...dialog, reason: v })} />
              <Field label={dialog.reason === "other" ? "Note (required)" : "Note"} value={dialog.note}
                onChange={(v) => setDialog({ ...dialog, note: v })} />
            </>
          ) : (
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
