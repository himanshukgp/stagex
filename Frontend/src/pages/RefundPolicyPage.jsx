import { Panel } from "../components";

// =============================================================================
// Cancellation & Refund Policy — the public page (checkpoint 4).
//
// The text is the client-supplied policy (IIG StageX Cancellation & Refund
// Policy, sections 1-10, received 2026-12-07), reproduced word for word. Do
// not paraphrase it here: a change of wording is a policy change, owned by the
// merchant, and must come with a new version in refund_policies (migration
// 013) and an updated effective date (§9).
//
// Open for the owner before publication:
//   * the effective date: the PDF carries none; EFFECTIVE_FROM mirrors the
//     date seeded in migration 013 and must be confirmed;
//   * the public domain: the PDF names iigstagex.ai, checkpoint 5 names
//     stagex.ai.
// The page is public (no sign-in), like Discover.
// =============================================================================

export const EFFECTIVE_FROM = "7 December 2026";

const h2 = { fontSize: "1rem", color: "var(--navy)", margin: "18px 0 6px" };
const p = { fontSize: ".88rem", lineHeight: 1.6, marginBottom: 8 };

export default function RefundPolicyPage() {
  return (
    <div style={{ maxWidth: 760 }}>
      <h1 style={{ color: "var(--navy)", fontSize: "1.45rem" }}>Cancellation &amp; Refund Policy</h1>
      <p className="muted mb" style={{ fontSize: ".8rem" }}>Effective {EFFECTIVE_FROM}</p>

      <Panel title="In short">
        <ul style={{ ...p, paddingLeft: 18 }}>
          <li>Cancel within <b>48 hours of successful payment</b> for a full refund, subject to transaction verification.
            You can do this yourself from My Events or My Bookings, or by contacting support.</li>
          <li>After 48 hours refunds are generally not available, except where the law requires one.</li>
          <li>If IIG StageX cancels an event or booking, you receive a full refund.</li>
          <li>Failed, duplicate or unauthorised transactions are handled separately; the 48-hour limit does not apply to them.</li>
        </ul>
        <p className="muted" style={{ fontSize: ".75rem" }}>This summary does not replace the policy below.</p>
      </Panel>

      <h2 style={h2}>1. Introduction</h2>
      <p style={p}>
        At IIG StageX, we are committed to maintaining a transparent and fair payment and refund process. This
        Cancellation &amp; Refund Policy outlines the terms governing cancellation requests, refund eligibility and
        refund processing for payments made through the IIG StageX platform.
      </p>

      <h2 style={h2}>2. Refund Eligibility</h2>
      <p style={p}>
        Users are eligible for a refund if a valid refund request is submitted within{" "}
        <b>48 hours from the date and time of successful payment</b>.
      </p>
      <ul style={{ ...p, paddingLeft: 18 }}>
        <li>Refund requests submitted within the stipulated 48-hour period will be eligible for a full refund, subject to transaction verification.</li>
        <li>Refund requests submitted after 48 hours will generally not be entertained, except where required under applicable law.</li>
        <li>Refunds will be applicable only to verified payments made through authorised IIG StageX payment channels.</li>
      </ul>

      <h2 style={h2}>3. Cancellation Policy</h2>
      <p style={p}>
        Users wishing to cancel their registration, booking or purchase must submit a cancellation request within 48
        hours of successful payment to qualify for a refund.
      </p>
      <p style={p}>
        Cancellation requests submitted beyond the stipulated period will not ordinarily qualify for a refund, subject
        to applicable statutory consumer rights.
      </p>

      <h2 style={h2}>4. How to Request a Refund</h2>
      <p style={p}>
        To initiate a refund request, users must contact the IIG StageX support team and provide the following
        information:
      </p>
      <ul style={{ ...p, paddingLeft: 18 }}>
        <li>Full name.</li>
        <li>Registered email address and mobile number.</li>
        <li>Transaction ID or payment reference number.</li>
        <li>Date and amount of payment.</li>
        <li>Reason for requesting a refund.</li>
      </ul>
      <p style={p}>
        The support team will verify the transaction details and process eligible refund requests. Eligibility will be
        determined based on the time the request was originally submitted, not when it is reviewed.
      </p>

      <h2 style={h2}>5. Refund Processing</h2>
      <p style={p}>
        Once the refund request has been verified and approved, the refund will be initiated through the original
        payment method used for the transaction.
      </p>
      <p style={p}>
        The time required for the refunded amount to reflect in the user's account may vary depending on the payment
        gateway, banking institution or payment service provider.
      </p>
      <p style={p}>Users will be notified once the refund has been initiated.</p>

      <h2 style={h2}>6. Failed or Duplicate Transactions</h2>
      <p style={p}>
        In the event of a failed transaction resulting in an amount being debited, or an unintended duplicate payment,
        users may contact the IIG StageX support team for assistance.
      </p>
      <p style={p}>
        Upon successful verification, the applicable amount will be refunded in accordance with relevant payment
        gateway procedures and applicable laws.
      </p>
      <p style={p}>
        The standard 48-hour refund request restriction shall not override any statutory rights relating to failed,
        duplicate or unauthorised transactions.
      </p>

      <h2 style={h2}>7. Cancellation by IIG StageX</h2>
      <p style={p}>
        If a confirmed event, programme, booking or paid service is cancelled by IIG StageX, affected users will be
        eligible for a full refund for the cancelled service.
      </p>
      <p style={p}>
        In the event of rescheduling, users will be informed of the revised arrangements and applicable refund options.
      </p>

      <h2 style={h2}>8. Non-Refundable Circumstances</h2>
      <p style={p}>Refunds will generally not be applicable in the following circumstances:</p>
      <ul style={{ ...p, paddingLeft: 18 }}>
        <li>Refund requests submitted after the stipulated 48-hour period.</li>
        <li>Fraudulent or invalid refund claims.</li>
        <li>Claims relating to payments not received by IIG StageX or its authorised payment partners.</li>
      </ul>
      <p style={p}>
        These restrictions shall not override any refund entitlement available under applicable consumer protection
        laws.
      </p>

      <h2 style={h2}>9. Amendments to This Policy</h2>
      <p style={p}>
        IIG StageX reserves the right to update or modify this Cancellation &amp; Refund Policy to reflect changes in
        operational procedures, payment systems or applicable laws.
      </p>
      <p style={p}>
        Any revised policy will be published on the official website with an updated effective date. Previously
        confirmed transactions will remain subject to the applicable terms at the time of payment, unless otherwise
        required by law.
      </p>

      <h2 style={h2}>10. Contact Us</h2>
      <p style={p}>For cancellation requests, refund assistance or payment-related concerns, please contact:</p>
      <p style={p}>
        <b>IIG StageX</b>
        <br />
        <b>Operating Entity:</b> Ingenuity and Innovation Global Arts and Humanities Private Limited
        <br />
        <b>Registered Office:</b> Plot No. B-66, Chandaka Industrial Estate, Patia, Bhubaneswar, Khordha, Odisha – 751024
        <br />
        <b>Email:</b> <a href="mailto:info@iigstagex.ai">info@iigstagex.ai</a>
        <br />
        <b>Contact Number:</b> <a href="tel:+919090030088">+919090030088</a>
        <br />
        <b>Website:</b> iigstagex.ai
      </p>
      <p style={p}>
        This Cancellation &amp; Refund Policy should be read in conjunction with the IIG StageX Terms &amp; Conditions
        and Privacy Policy.
      </p>
      <p style={p}>
        Nothing in this policy shall limit or exclude any statutory consumer rights available under applicable laws of
        India.
      </p>
    </div>
  );
}
