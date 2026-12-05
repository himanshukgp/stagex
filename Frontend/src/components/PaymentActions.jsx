import Button from "./Button";

export default function PaymentActions({ order, busy, awaitingVerification, onPrepare, onPay }) {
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
  return <>
    <p className="muted mt">Razorpay test checkout will not charge you.</p>
    <Button variant="g" className="mt" disabled={busy} onClick={() => onPay()}>
      {busy ? "Processing…" : awaitingVerification ? "Retry verification" : `Pay ₹${amount} in test mode`}
    </Button>
  </>;
}
