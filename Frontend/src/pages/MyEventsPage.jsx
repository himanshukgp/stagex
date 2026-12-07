import { useCallback, useEffect, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import { myApi, registrationsApi } from "../api/endpoints";
import { Panel, Badge, Button, Spinner, Alert, Empty, Pagination, usePaged } from "../components";
import { describeRegistration, resumeDraft, refundWindowText, REFUND_POLICY_PATH } from "../utils/registrationStatus";

const posTone = { gold: "gold", silver: "purple", bronze: "pending", participation: "done" };

// MyEventsPage — the family's registrations with per-participant entries, plus
// the Event Admin's notifications, media, winners and certificates (§6).
// Unpaid drafts are labelled as such, with Complete payment / Discard.
export default function MyEventsPage() {
  const navigate = useNavigate();
  const [items, setItems] = useState([]);
  const [notes, setNotes] = useState([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [busyId, setBusyId] = useState("");
  const [notice, setNotice] = useState("");
  // Cancellation of a paid registration (gap #6): reasons come from the server.
  const [reasons, setReasons] = useState([]);
  const [cancelling, setCancelling] = useState(null);
  const [reason, setReason] = useState("");
  const [note, setNote] = useState("");

  const { pageItems, page, setPage, totalPages } = usePaged(items, 6);

  const load = useCallback(async () => {
    try {
      const [events, notifications] = await Promise.all([myApi.events(), myApi.notifications()]);
      setItems(events || []);
      setNotes(notifications || []);
    } catch (e) {
      setError(e.message);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => { load(); }, [load]);

  // Resume re-opens the event with the same selection; the server answers
  // with the same draft and its open payment order.
  const resume = (r) => navigate(`/events/${r.eventId}`, { state: { resume: resumeDraft(r) } });

  const discard = async (r) => {
    if (!window.confirm(`Discard the unpaid registration for ${r.eventName}? Its places are released.`)) return;
    setError("");
    setBusyId(r.registrationId);
    try {
      await registrationsApi.discard(r.registrationId);
      await load();
    } catch (e) {
      setError(e.message);
    } finally {
      setBusyId("");
    }
  };

  const openCancel = async (r) => {
    setError("");
    setNotice("");
    setReason("");
    setNote("");
    setCancelling(r);
    if (reasons.length === 0) {
      try {
        setReasons((await registrationsApi.cancellationReasons()) || []);
      } catch (e) {
        setError(e.message);
      }
    }
  };

  const submitCancel = async () => {
    const r = cancelling;
    setBusyId(r.registrationId);
    setError("");
    try {
      const res = await registrationsApi.cancel(r.registrationId, reason, note);
      setCancelling(null);
      setNotice(res.refundStatus === "pending_offline"
        ? `Registration for ${r.eventName} cancelled within the 48-hour window. A full refund of ₹${res.refundAmount} will be initiated to your original payment method after verification; this page shows when it is initiated.`
        : `Registration for ${r.eventName} cancelled.`);
      await load();
    } catch (e) {
      setError(e.message);
    } finally {
      setBusyId("");
    }
  };

  if (loading) return <Spinner />;

  return (
    <>
      <div className="mb">
        <h1 style={{ color: "var(--navy)", fontSize: "1.45rem" }}>My Events</h1>
        <p className="muted">Everything your family has registered for.</p>
      </div>
      <Alert>{error}</Alert>
      {notice && <div className="alert ok">{notice}</div>}

      {notes.length > 0 && (
        <Panel title="🔔 Notifications">
          {notes.map((n, i) => (
            <div key={i} style={{ padding: "8px 0", borderBottom: "1px solid var(--line)" }}>
              <div className="row spread">
                <b style={{ fontSize: ".9rem" }}>{n.title}</b>
                <span className="muted" style={{ fontSize: ".72rem" }}>{n.eventName} · {n.createdAt}</span>
              </div>
              <div className="muted" style={{ fontSize: ".82rem" }}>{n.message}</div>
            </div>
          ))}
        </Panel>
      )}

      {items.length === 0 ? (
        <Empty>No registrations yet — discover an event to get started.</Empty>
      ) : (
        <>
          {pageItems.map((r) => {
            const view = describeRegistration(r);
            return (
            <Panel
              key={r.registrationId}
              title={r.eventName}
              actions={<Badge tone={view.tone}>{view.label}</Badge>}
            >
              <div className="muted mb" style={{ fontSize: ".82rem" }}>
                📍 {r.city} · {new Date(r.startDate).toLocaleDateString()} · {view.amount}
              </div>
              {(view.canResume || view.canDiscard) && (
                <div className="row mb" style={{ gap: 8 }}>
                  {view.canResume && (
                    <Button variant="g" size="sm" disabled={busyId === r.registrationId} onClick={() => resume(r)}>
                      {view.resumeLabel}
                    </Button>
                  )}
                  {view.canDiscard && (
                    <Button variant="o" size="sm" disabled={busyId === r.registrationId} onClick={() => discard(r)}>
                      Discard
                    </Button>
                  )}
                </div>
              )}
              {view.refund && (
                <div className="muted mb" style={{ fontSize: ".82rem" }}>{view.refund}</div>
              )}
              {view.canCancel && cancelling?.registrationId !== r.registrationId && (
                <div className="row mb" style={{ gap: 8, alignItems: "center" }}>
                  <Button variant="o" size="sm" onClick={() => openCancel(r)}>Cancel registration</Button>
                  <span className="muted" style={{ fontSize: ".75rem" }}>{refundWindowText(r.refundDeadline)}</span>
                </div>
              )}
              {view.cannotCancelWhy && (
                <div className="muted mb" style={{ fontSize: ".75rem" }}>
                  Self-service cancellation closed: {view.cannotCancelWhy}.{" "}
                  <Link to={REFUND_POLICY_PATH}>Cancellation &amp; Refund Policy</Link>
                </div>
              )}
              {cancelling?.registrationId === r.registrationId && (
                <div className="alert mb" style={{ background: "#fff", border: "1.5px solid var(--line)" }}>
                  <p className="muted" style={{ fontSize: ".8rem", marginBottom: 12 }}>
                    Cancel all {r.entries.length} entr{r.entries.length === 1 ? "y" : "ies"} for <b>{r.eventName}</b>{" "}
                    (₹{r.total} paid)? The places are released at once. Within 48 hours of payment you receive a{" "}
                    <b>full refund</b>, initiated to your original payment method after verification; you are notified when it is
                    initiated. <Link to={REFUND_POLICY_PATH}>Policy</Link>
                  </p>
                  <div className="f">
                    <select className={reason ? "filled" : ""} value={reason} onChange={(e) => setReason(e.target.value)}>
                      <option value="" disabled hidden></option>
                      {reasons.map((x) => <option key={x.code} value={x.code}>{x.label}</option>)}
                    </select>
                    <label>Why are you cancelling?</label>
                  </div>
                  <div className="f mt">
                    <textarea placeholder=" " rows={3} value={note} onChange={(e) => setNote(e.target.value)} />
                    <label>{reason === "other" ? "Please describe (required)" : "Anything to add? (optional)"}</label>
                  </div>
                  <div className="row mt" style={{ gap: 8 }}>
                    <Button onClick={submitCancel}
                      disabled={busyId === r.registrationId || !reason || (reason === "other" && !note.trim())}>
                      {busyId === r.registrationId ? "Cancelling…" : "Confirm cancellation"}
                    </Button>
                    <Button variant="o" onClick={() => setCancelling(null)} disabled={busyId === r.registrationId}>
                      Keep my registration
                    </Button>
                  </div>
                </div>
              )}
              {r.entries.map((en) => (
                <div className="row spread" key={en.entryId} style={{ padding: "6px 0", borderBottom: "1px solid var(--line)" }}>
                  <span>{en.personName} · {en.categoryName}</span>
                  <Badge tone="purple">#{en.entryCode}</Badge>
                </div>
              ))}

              {r.winners?.length > 0 && (
                <div className="mt">
                  <b style={{ fontSize: ".85rem", color: "var(--navy)" }}>🏆 Winners</b>
                  <div className="row" style={{ gap: 8, marginTop: 6 }}>
                    {r.winners.map((w, i) => (
                      <Badge key={i} tone={posTone[w.position] || "purple"}>{w.position} · {w.personName}</Badge>
                    ))}
                  </div>
                </div>
              )}

              {r.certificates?.length > 0 && (
                <div className="mt">
                  <b style={{ fontSize: ".85rem", color: "var(--navy)" }}>🎖 Your certificates</b>
                  {r.certificates.map((c, i) => (
                    <div className="row spread" key={i} style={{ padding: "6px 0" }}>
                      <span>{c.personName} · {c.position} · #{c.certCode}</span>
                      {c.fileUrl && (
                        <a className="btn btn-o btn-sm" href={c.fileUrl} target="_blank" rel="noreferrer">View certificate</a>
                      )}
                    </div>
                  ))}
                </div>
              )}

              {r.media?.length > 0 && (
                <div className="mt">
                  <b style={{ fontSize: ".85rem", color: "var(--navy)" }}>📸 Event gallery</b>
                  <div className="row" style={{ gap: 10, flexWrap: "wrap", marginTop: 6 }}>
                    {r.media.map((m, i) =>
                      m.kind === "video" ? (
                        <video key={i} src={m.url} controls style={{ width: 160, height: 110, borderRadius: 10, objectFit: "cover", background: "#000" }} />
                      ) : (
                        <a key={i} href={m.url} target="_blank" rel="noreferrer">
                          <img src={m.url} alt="" style={{ width: 160, height: 110, borderRadius: 10, objectFit: "cover" }} />
                        </a>
                      )
                    )}
                  </div>
                </div>
              )}
            </Panel>
            );
          })}
          <Pagination page={page} totalPages={totalPages} onChange={setPage} />
        </>
      )}
    </>
  );
}
