import Button from "./Button";

// Shown wherever a purchase would start while the server has collections
// closed. The server's own message is preferred so the wording lives in one
// place; the fallback covers a server that sent none.
export function SalesClosedNotice({ message }) {
  return <p className="alert mt" role="status">
    {message || "Online purchases are not open yet. Prices are shown for review."}
  </p>;
}

// PaymentActions renders the one control that moves a purchase forward for the
// order the server returned. It never decides prices or outcomes: the order's
// provider and mode come from the server, and so does `salesClosed`.
export default function PaymentActions({ order, busy, awaitingVerification, onPrepare, onPay, salesClosed }) {
  // salesClosed is the server's message, or true when it sent none.
  if (salesClosed) return <SalesClosedNotice message={typeof salesClosed === "string" ? salesClosed : ""} />;
  if (!order) {
    return <Button className="mt" disabled={busy} onClick={onPrepare}>
      {busy ? "Preparing payment…" : "Prepare payment"}
    </Button>;
  }
  if (order.provider === "mock") {
    return <div className="row mt" style={{ flexWrap: "wrap", gap: 8 }}>
      <Button variant="g" disabled={busy} onClick={() => onPay(true)}>Complete demo payment</Button>
    </div>;
  }
  if (order.provider === "free") {
    return <Button className="mt" disabled={busy} onClick={() => onPay()}>Confirm for free</Button>;
  }
  if (order.provider !== "razorpay") {
    return <p className="alert err">This payment provider is unavailable.</p>;
  }
  const amount = (order.amountPaise / 100).toLocaleString("en-IN", { maximumFractionDigits: 2 });
  const live = order.mode === "live";
  return <>
    <p className="muted mt">
      {live ? "You will pay securely through Razorpay." : "Razorpay test checkout will not charge you."}
    </p>
    <Button variant="g" className="mt" disabled={busy} onClick={() => onPay()}>
      {busy ? "Processing…" : awaitingVerification ? "Retry verification"
        : live ? `Pay ₹${amount}` : `Pay ₹${amount} in test mode`}
    </Button>
  </>;
}
