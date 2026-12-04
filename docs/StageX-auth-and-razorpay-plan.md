# IIG StageX — Parent Auth & Razorpay Payment Implementation Plan

**References:** [StageX-gap-analysis.md](./StageX-gap-analysis.md) (Blockers **B1** & **B2**)

This document covers the architecture, options, recommendations, and exact codebase changes needed to unblock:

1. **Blocker B1 — Parent Authentication:** Sign up, Password/OTP login, and Forgot/Reset password using **Firebase Phone Auth now** with a clean, zero-migration swap to **MSG91 (DLT SMS OTP) later**.
2. **Blocker B2 — Razorpay Payments:** Real gateway integration for **both** performer registrations and audience ticket bookings using **Razorpay Standard Checkout + Server HMAC Verification + Webhooks**.

---

## Part 1: Parent Login, Signup & Password Reset (Blocker B1)

### 1.1 Current State in the Codebase

- **Account model:** One 10-digit Indian mobile number = one `families` account (`Backend/internal/platform/database/migrations/002_client_tables.sql`).
- **Backend:** `Backend/internal/auth/service.go` generates a 6-digit OTP, stores its SHA-256 hash in `otp_challenges`, and enforces 3 verify attempts + 5-minute expiry (`OTP_TTL`).
- **Gaps:**
  - No real SMS provider; `SendOTP` returns `devOtp` in JSON when `APP_ENV != "production"`.
  - OTP login is disabled in dev mode (`403`) and hardcoded off in `Frontend/src/pages/AuthPage.jsx`.
  - **Forgot / Reset Password** does not exist (`purpose: "reset"` is documented in the schema, but no reset endpoint or UI exists).
  - **No rate limiting** on `/api/auth/*` (OTP bombing and password brute-force risk).
  - **No 401 session handling** in `Frontend/src/api/client.js`, and `JWT_TTL` is currently 30 days.

---

### 1.2 Options Compared

| Option | How it works | Pros | Cons |
|---|---|---|---|
| **A. Indian SMS OTP (MSG91 / 2Factor / Fast2SMS)** | Backend generates OTP, sends via SMS API, verifies against `otp_challenges`. | Fits existing DB/UI 1:1; lowest cost (~₹0.15–0.25/SMS); works for all Indian parents. | Requires **TRAI DLT registration** (Entity ID + Sender ID + approved template), which takes 3–7 business days. |
| **B. WhatsApp OTP (MSG91 / Gupshup / Meta Cloud API)** | Deliver OTP via a Meta Authentication template on WhatsApp. | High delivery rate in India; no TRAI DLT needed. | Requires Meta Business Manager + WABA setup; fails for users without WhatsApp. |
| **C. Firebase Phone Auth** | Frontend Firebase SDK sends & verifies SMS OTP → returns signed Firebase ID Token → Go backend verifies token and issues StageX JWT. | Zero DLT delay; built-in reCAPTCHA & abuse protection; fast to ship. | Requires Blaze plan for production SMS; higher per-SMS cost in India (~₹0.80–1.50/SMS after free quota). |
| **D. Email + Password (Resend / AWS SES)** | Verify via email OTP; reset password via email. | Zero DLT delay; nearly free. | Needs new `email` column on `families`; less natural than mobile number for Indian parents. |

### 1.3 Recommended Strategy: Firebase Now → MSG91 Later (Zero Migration)

**Core architectural rule:** **Never use Firebase as your user database.**

Keep Postgres (`families`) and your own StageX JWT (`Backend/internal/platform/auth`) as the single source of truth. Treat Firebase strictly as a **phone-verification proof provider** ("prove the caller owns `+91XXXXXXXXXX` right now").

When TRAI DLT + MSG91 is approved later:
- **Zero user migration** — every parent's `families` row (phone, name, bcrypt `password_hash`) is already in Postgres.
- **One config switch** — flip `OTP_PROVIDER=firebase` → `OTP_PROVIDER=msg91` on the backend and `VITE_OTP_PROVIDER=firebase` → `VITE_OTP_PROVIDER=sms` on the frontend.

---

### 1.4 The 4 Parent Auth Flows

| Flow | User Steps | With Firebase (Now) | With MSG91 (Later) |
|---|---|---|---|
| **1. Sign Up** | Phone → OTP → Name + Password | Frontend verifies OTP via Firebase SDK → sends `{ phone, name, password, firebaseIdToken }` to `POST /api/auth/register` | Frontend sends `{ phone, name, password, otp }` to `POST /api/auth/register` |
| **2. Login (Password)** *(default)* | Phone + Password | **No Firebase / no SMS.** `POST /api/auth/login` checks bcrypt hash in Postgres directly. | Same |
| **3. Login (OTP)** | Phone → OTP | Frontend verifies OTP via Firebase SDK → sends `{ phone, firebaseIdToken }` to `POST /api/auth/login` | Frontend sends `{ phone, otp }` to `POST /api/auth/login` |
| **4. Forgot / Reset Password** | Phone → OTP → New Password | Frontend verifies OTP via Firebase SDK → sends `{ phone, newPassword, firebaseIdToken }` to `POST /api/auth/password/reset` | Frontend sends `{ phone, newPassword, otp }` to `POST /api/auth/password/reset` |

```mermaid
sequenceDiagram
    actor Parent
    participant Web as Frontend (React)
    participant FB as Firebase Auth
    participant API as Backend (Go)
    participant DB as Postgres (families)

    Parent->>Web: Enter phone + click "Send OTP"
    Web->>FB: signInWithPhoneNumber("+91" + phone, recaptcha)
    FB-->>Parent: SMS with 6-digit OTP
    Parent->>Web: Enter 6-digit OTP (+ name/password if signup/reset)
    Web->>FB: confirmationResult.confirm(code)
    FB-->>Web: Signed Firebase ID Token (JWT)
    Web->>API: POST /api/auth/{register|login|password/reset} (with firebaseIdToken)
    API->>API: Verify RS256 signature, aud, iss, auth_time <= 5m, phone_number match
    API->>DB: Read/Write families row
    API-->>Web: StageX JWT + Family profile
```

---

### 1.5 Firebase Gotchas to Keep in Mind

1. **Billing plan:** Firebase Phone Auth requires the **Blaze (pay-as-you-go)** plan to send real SMS in production. For local dev/QA, configure **test phone numbers** with fixed OTPs in Firebase Console (100% free, no SMS sent).
2. **Keep Password login as the default:** Defaulting Login to Password and using OTP for Signup, Forgot Password, and optional OTP Login keeps Firebase SMS volume very low until MSG91 is ready.
3. **No Firebase Admin SDK needed in Go:** Verify Firebase ID Tokens using Google's public X.509 certs (`https://www.googleapis.com/robot/v1/metadata/x509/securetoken@system.gserviceaccount.com`) + `golang-jwt/jwt/v5` (already in `Backend/go.mod`). Only `FIREBASE_PROJECT_ID` is needed—no service-account JSON file.

---

### 1.6 Codebase Implementation Checklist (Parent Auth)

#### Backend (`Backend/`)
- [ ] **Firebase ID token verifier** — create `Backend/internal/platform/firebase/verifier.go`:
  - Fetch & cache Google's public certs (respecting `Cache-Control` `max-age`).
  - Verify RS256 signature, `aud == FIREBASE_PROJECT_ID`, `iss == "https://securetoken.google.com/" + FIREBASE_PROJECT_ID`, `exp` valid, `auth_time` within last 5 minutes (prevents token replay), and `phone_number` matches `"+91" + phone`.
- [ ] **OTP sender abstraction (for MSG91 later)** — in `Backend/internal/auth/`:
  - Define `OTPSender` interface: `Send(ctx context.Context, phone, code, purpose string) error`.
  - Implement `DevSender` (no-op) now; add `MSG91Sender` when DLT is approved.
- [ ] **Phone proof verification in `auth.Service`** (`Backend/internal/auth/service.go`, `model.go`):
  - Accept either `otp` or `firebaseIdToken` in `registerRequest`, `loginRequest`, and `resetPasswordRequest`.
  - Add helper `verifyPhoneProof(ctx, phone, purpose, otp, firebaseIDToken)` that routes based on `OTP_PROVIDER` (`dev` | `firebase` | `msg91`).
- [ ] **Forgot / Reset Password**:
  - Add `UpdatePassword(ctx, familyID, passwordHash)` to `FamilyRepository` (`Backend/internal/auth/repository.go`).
  - Add `ResetPassword(ctx, phone, newPassword, otp, firebaseIDToken)` to `Backend/internal/auth/service.go`.
  - Wire `POST /api/auth/password/reset` in `controller.go` and `routes.go`.
- [ ] **Config** (`Backend/internal/config/config.go` & `Backend/cmd/server/main.go`):
  - Add `OTP_PROVIDER` (`dev` | `firebase` | `msg91`), `FIREBASE_PROJECT_ID`, and later `MSG91_AUTH_KEY` / `MSG91_TEMPLATE_ID`.
  - In `Validate()`, reject `OTP_PROVIDER=dev` when `APP_ENV=production` and require `FIREBASE_PROJECT_ID` when `OTP_PROVIDER=firebase`.
  - Shorten `JWT_TTL` default from `30*24h` to `7*24h` (or `24h`).
- [ ] **Rate limiting** — create `Backend/internal/platform/middleware/ratelimit.go`:
  - Per-IP and per-phone token bucket for `/api/auth/otp/send` (e.g., 1/60s & 5/hr per phone) and `/api/auth/login` + `/api/auth/password/reset` (e.g., 10/15m).
- [ ] **Unit tests** — update `Backend/internal/auth/service_test.go` to cover `ResetPassword`, Firebase proof verification (via mock verifier), and OTP login enabled outside dev mode.

#### Frontend (`Frontend/`)
- [ ] **Config** (`Frontend/src/config/index.js`):
  - Add `VITE_OTP_PROVIDER` (`dev` | `firebase` | `sms`) and Firebase web config (`VITE_FIREBASE_API_KEY`, `VITE_FIREBASE_AUTH_DOMAIN`, `VITE_FIREBASE_PROJECT_ID`, `VITE_FIREBASE_APP_ID`).
- [ ] **OTP helper** — create `Frontend/src/utils/phoneOtp.js`:
  - Expose `sendOtp(phone, purpose)` and `confirmOtp(code)`.
  - In `firebase` mode: initialize Firebase Auth, manage invisible `RecaptchaVerifier`, call `signInWithPhoneNumber`, return `{ firebaseIdToken }`.
  - In `dev` / `sms` mode: call `authApi.sendOtp(phone, purpose)` and return `{ otp }`.
- [ ] **API client & endpoints**:
  - Add `authApi.resetPassword` and `firebaseIdToken` support in `Frontend/src/api/endpoints.js`.
  - Handle `401` globally in `Frontend/src/api/client.js` (clear `stagex.token` / `stagex.family` and redirect to `/auth`).
- [ ] **Auth UI** (`Frontend/src/pages/AuthPage.jsx`):
  - **Login:** Password (default) / OTP toggle + **"Forgot password?"** link.
  - **Register:** Phone → Send OTP → Enter OTP + Name + Password → Create account.
  - **Reset Password:** Phone → Send OTP → Enter OTP + New Password → Reset password.

---

## Part 2: Razorpay Payment Integration (Blocker B2)

### 2.1 Current State in the Codebase

There are **two separate payment flows**, both currently mocked and trusting `{"success": true}` from the client:

1. **Performer Registration Payments** (`payments` table):
   - Backend: `Backend/internal/payments/` (`MockProvider` wired in `Backend/cmd/server/main.go`).
   - Endpoints: `POST /api/payments/order`, `POST /api/payments/confirm`.
   - Frontend: `Frontend/src/pages/EventDetailPage.jsx`.
2. **Audience Ticket Booking Payments** (`booking_payments` table):
   - Backend: `Backend/internal/tickets/service.go` & `repository.go` (`StartPayment` hardcodes `provider='mock'`).
   - Endpoints: `POST /api/tickets/bookings/{id}/pay`, `POST /api/tickets/bookings/{id}/confirm`.
   - Frontend: `Frontend/src/pages/BookTicketsPage.jsx`.
   - Already has an idempotent, concurrency-safe state machine (`DecideConfirm` in `Backend/internal/tickets/logic.go`) with `PAYMENT_GRACE` and duplicate-delivery handling (`AlreadyDone`).

---

### 2.2 Options Compared

| Option | How it works | Pros | Cons |
|---|---|---|---|
| **A. Standard Checkout (Orders API) + HMAC Verify + Webhook** *(Recommended)* | Backend creates Razorpay Order → Frontend opens `checkout.js` modal → Frontend sends `order_id`, `payment_id`, `signature` to backend for HMAC-SHA256 verification → Razorpay also sends `payment.captured` / `payment.failed` webhook. | Best UX (UPI QR/intent, cards, net-banking inside the app); zero money loss if user closes browser mid-UPI; fits existing order→confirm architecture. | Needs a public HTTPS webhook endpoint + idempotent settlement. |
| **B. Standard Checkout + Client Verify ONLY (no webhook)** | Relies only on the browser callback hitting `/confirm`. | Slightly faster to build. | **Unsafe for UPI in India.** Users switching to GPay/PhonePe often lose/close the browser tab—money is debited while DB stays `pending`. |
| **C. Hosted Payment Links / Redirect** | Redirects user away to Razorpay's hosted page. | No `checkout.js` on frontend. | Clunky UX; loses the 15-min seat-hold countdown context during checkout. |

### 2.3 End-to-End Flow (Option A)

```mermaid
sequenceDiagram
    actor Parent
    participant Web as Frontend (checkout.js)
    participant API as Backend (Go)
    participant RZP as Razorpay API
    participant DB as Postgres

    Parent->>Web: Click "Pay ₹X"
    Web->>API: POST /api/payments/order (or /api/tickets/bookings/{id}/pay)
    API->>RZP: POST /v1/orders (amount in paise, receipt, notes: {kind, ref_id})
    RZP-->>API: { id: "order_xxx" }
    API->>DB: Insert payments / booking_payments (status: created/processing)
    API-->>Web: { orderId, amountPaise, keyId }

    Web->>RZP: Open Razorpay Checkout modal
    Parent->>RZP: Pays via UPI / Card / Netbanking
    RZP-->>Web: handler({ razorpay_order_id, razorpay_payment_id, razorpay_signature })

    par Instant UI confirmation
        Web->>API: POST /confirm (order_id, payment_id, signature)
        API->>API: Verify HMAC-SHA256(order_id + "|" + payment_id, KEY_SECRET)
        API->>DB: Mark paid/confirmed (idempotent)
        API-->>Web: Confirmed
    and Server-to-server truth (handles closed tab / dropped network)
        RZP->>API: POST /api/webhooks/razorpay (X-Razorpay-Signature)
        API->>API: Verify HMAC-SHA256(rawBody, WEBHOOK_SECRET)
        API->>DB: Mark paid/confirmed or failed (idempotent)
        API-->>RZP: 200 OK
    end
```

---

### 2.4 Codebase Implementation Checklist (Razorpay)

#### Shared Razorpay Client & Config (`Backend/`)
- [ ] **Shared platform client** — create `Backend/internal/platform/razorpay/`:
  - `client.go`: `CreateOrder(ctx, amountPaise int64, receipt string, notes map[string]string)` calling `POST https://api.razorpay.com/v1/orders` via `net/http` with Basic Auth.
  - `verify.go`:
    - `VerifyCheckoutSignature(orderID, paymentID, signature, keySecret)` (constant-time `hmac.Equal`).
    - `VerifyWebhookSignature(rawBody []byte, headerSig, webhookSecret)` (constant-time `hmac.Equal`).
- [ ] **Config** (`Backend/internal/config/config.go`):
  - Add `RAZORPAY_KEY_ID`, `RAZORPAY_KEY_SECRET`, `RAZORPAY_WEBHOOK_SECRET`.
  - In `Validate()`, require all three when `APP_ENV=production`. Keep `MockProvider` only for local dev when keys are unset.

#### Database Migration (`Backend/internal/platform/database/migrations/`)
- [ ] Add `009_razorpay_payments.sql`:
  - `payments`: add `payment_ref TEXT`, `failure_reason TEXT`, `settled_at TIMESTAMPTZ`, and `UNIQUE (order_ref)` for idempotency.
  - `booking_payments`: add `gateway_payment_id TEXT` to store `razorpay_payment_id` alongside `provider_ref` (`razorpay_order_id`).

#### Registration Payments (`Backend/internal/payments/`)
- [ ] Implement `RazorpayProvider` satisfying `Provider`; tag orders with `notes: {"kind": "registration", "ref_id": regID}`.
- [ ] Return `keyId`, `currency: "INR"`, and `amountPaise` in `Order`.
- [ ] **Remove `success: bool`** from `POST /api/payments/confirm` (`model.go`, `service.go`). Require `{ registrationId, razorpayOrderId, razorpayPaymentId, razorpaySignature }`, verify HMAC signature, and mark `paid` idempotently.
- [ ] Add `SettleFromWebhook(ctx, orderID, paymentID, succeeded, reason)` for the webhook handler.

#### Ticket Booking Payments (`Backend/internal/tickets/`)
- [ ] Inject the Razorpay client into `tickets.Service` (`Backend/cmd/server/main.go`).
- [ ] In `StartPayment`, create a Razorpay order with `notes: {"kind": "ticket_booking", "ref_id": bookingID}` (or reuse an existing `processing` order so double-clicks don't create duplicate orders) and store `provider='razorpay'`, `provider_ref=orderID`. Return `keyId` in `PaymentIntent`.
- [ ] **Remove `success: bool`** from `POST /api/tickets/bookings/{id}/confirm`. Verify HMAC signature before calling `ApplyConfirm(..., true)`.
- [ ] Add `SettleFromWebhook(ctx, orderID, paymentID, succeeded)` that looks up the booking by `booking_payments.provider_ref` and runs the existing `ApplyConfirm` + `DecideConfirm` flow.

#### Webhook Endpoint (`Backend/`)
- [ ] Register `POST /api/webhooks/razorpay` (public, no JWT middleware) in `Backend/cmd/server/main.go`.
- [ ] Read raw body, verify `X-Razorpay-Signature`, parse `event` (`payment.captured`, `payment.failed`), route by `notes.kind` (or DB lookup by `order_id`), and return `200 OK` on success or duplicate replay.

#### Frontend (`Frontend/`)
- [ ] Load `https://checkout.razorpay.com/v1/checkout.js` in `Frontend/index.html` (or lazy-load in `Frontend/src/utils/razorpay.js`).
- [ ] Update `paymentsApi.confirm` and `ticketsApi.confirm` in `Frontend/src/api/endpoints.js` to send `{ razorpayOrderId, razorpayPaymentId, razorpaySignature }`.
- [ ] Replace "Complete demo payment" in `Frontend/src/pages/EventDetailPage.jsx` and `Frontend/src/pages/BookTicketsPage.jsx` with opening `new window.Razorpay({...}).open()`.

#### Testing
- [ ] Unit tests in `Backend/internal/platform/razorpay/verify_test.go`, `Backend/internal/payments/service_test.go`, and `Backend/internal/tickets/logic_test.go` covering valid/invalid signatures, failed payments, and duplicate webhook replays.
- [ ] End-to-end test in Razorpay **Test Mode** (`rzp_test_...`) using Razorpay's test UPI/cards and a tunneled webhook (e.g., `ngrok` / Cloudflare Tunnel) before switching to live keys.

---

## Environment Variables Summary

```env
# --- Parent Auth ---
APP_ENV=production                      # dev | staging | production
OTP_PROVIDER=firebase                   # dev | firebase | msg91
FIREBASE_PROJECT_ID=your-project-id     # required when OTP_PROVIDER=firebase
# MSG91_AUTH_KEY=...                    # required later when OTP_PROVIDER=msg91
# MSG91_TEMPLATE_ID=...                 # required later when OTP_PROVIDER=msg91
JWT_TTL=168h                            # 7 days (down from 30 days)

# --- Razorpay ---
RAZORPAY_KEY_ID=rzp_test_...
RAZORPAY_KEY_SECRET=...
RAZORPAY_WEBHOOK_SECRET=...

# --- Frontend (Vite build args) ---
VITE_OTP_PROVIDER=firebase              # dev | firebase | sms
VITE_FIREBASE_API_KEY=...
VITE_FIREBASE_AUTH_DOMAIN=...
VITE_FIREBASE_PROJECT_ID=...
VITE_FIREBASE_APP_ID=...
```
