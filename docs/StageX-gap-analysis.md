# IIG StageX — Gap Analysis & Verified Limitations

**Date:** 24 Nov 2026<br>
**Compared against:** *IIG StageX — Product Requirements Document v1.0 (July 2026)*<br>
**Build checked:** branch `feat/public-demo-launch` (working tree), deployed to `stagex.zaubx.com` / `admin.stagex.zaubx.com` on 23 Nov 2026

---

## How this was checked

- I read every reported issue against the source code and gave each a status: **Confirmed**, **Partly confirmed** or **Not reproduced**.
- I compared the live participant bundle (`/assets/index-DbjJ3umZ.js`) with the source. It contains the demo banner and the "Complete demo payment" button, and the OTP-login and Aadhaar fields are gone. So **the live site runs the uncommitted changes on this branch, not a commit**. Line references below are to that working tree.
- On the live API I only read the public `GET /api/events` endpoints. I created no accounts, registrations or bookings in production. Every behaviour below comes from reading the code, not from a live test run.

---

## 1. Summary

| # | Item | Status | Severity |
|---|---|---|---|
| B1 | OTP is mocked (no SMS) | Confirmed: known blocker | **Blocker** |
| B2 | Payment is mocked (no gateway) | Confirmed: known blocker | **Blocker** |
| 1 | Logout button | Confirmed | High |
| 2 | Duet option is being enforced | Confirmed (see notes) | High |
| 3 | Back button missing | Confirmed | Medium |
| 4 | Multiple pending payments | Confirmed | High |
| 5 | Multiple bookings per family | Confirmed | High |
| 6 | Participation cancellation not happening | Confirmed: not built | High |
| A1–A7 | Other defects found while checking | Confirmed | Medium–High |
| §5 | PRD modules not yet built | Gap | Phase-1 scope |

---

## 2. Known blockers

### B1 — OTP is mocked
- No SMS provider is integrated. `SendOTP` saves a code and, in dev mode, **returns it in the API response** (`Backend/internal/auth/service.go`).
- The live site still shows the sign-up OTP on screen, so production runs with `APP_ENV` not set to `production`. **This means a phone number is never actually verified**: anyone can register any number.
- On this branch, OTP *login* is turned off in dev mode (now returns 403) and the "Use OTP" chip is removed. Logging in is password-only.
- **Forgot/reset password does not exist** (PRD SX-FR-112). A user who forgets their password has no way back in except through Ops.
- OTP rate-limiting and lockout after failures (SX-FR-111) are not implemented. No rate limiter exists anywhere in either API.

### B2 — Payment is mocked
- `payments.MockProvider` makes up order references. `POST /api/payments/confirm` takes `{"success": true}` **from the client** (`Backend/internal/payments/service.go:84`), so anyone can mark a registration paid with one API call.
- Ticket bookings use the same mock settlement.
- Missing pieces from PRD §8.6: a real Indian payment gateway (UPI, cards, net-banking), gateway webhooks with signature checks, invoices and receipts with GST (SX-FR-151), reconciliation (SX-FR-153), and a refund policy and refund handling for **registrations** (SX-FR-154). Today refunds exist only for ticket bookings, and only offline.

---

## 3. Reported issues — verified

### 1. Logout button — **Confirmed**
- **Participant app:** there is no Logout button. Clicking the round initials avatar in the header logs you out immediately, with no menu and no confirmation (`Frontend/src/layout/Layout.jsx:51-60`). The only hint is a hover tooltip, which doesn't exist on phones, and the PRD calls the product mobile-first.
- **Admin console:** has a proper "Log out" button. No change needed there.
- **Related:** logging out only clears localStorage. The JWT stays valid for **30 days** (`Backend/internal/config/config.go:53`) and the server cannot revoke it. If a token expires, the app doesn't notice: `api/client.js` never handles a 401, so the user looks logged in while every call fails.
- **Fix:** add a profile menu with an explicit "Log out" item. On any 401, clear the session and redirect to `/auth`. Shorten the JWT lifetime or add refresh tokens.

### 2. Duet option is being enforced — **Confirmed (two causes)**
The live event *Monthly Drama* has one category, Folk Dance 17–21, saved as **`duet`**. Two defects together produce what you saw:

1. **Once saved, a category's Type cannot be changed.** In the Event Admin wizard, editing an event only *adds* new age-group rows and *deletes* removed ones. Changes to existing rows (Type **or Fee**) are silently dropped (`AdminFrontend/src/pages/event/EventWizard.jsx:117-127`). The API has no update endpoint for event categories, only `POST` and `DELETE` (`AdminBackend/internal/eventadmin/categories.go`). So a category saved as Duet stays Duet: the dropdown shows your new choice, but it is never saved.
2. **Participants never see the type, and it does nothing.** Registration treats every entry as one person in one category (`Backend/internal/registrations/service.go`). A "duet" is entered by a single child, with no partner and no pairing. The `min_group_size` / `max_group_size` columns exist but nothing reads them.

**Fix:** add `PATCH /admin/event/categories/{id}` and save edited rows in the wizard. Block changing the type once entries exist. Show the type on the event page. Build real duet/group registration (pick 2 or N members, one fee per entry, group name and coordinator: SX-FR-140/142).

> If by "enforced" you meant something else, such as duet being forced on the participant side, tell me and I'll re-check that path.

### 3. Back button missing — **Confirmed**
- **Event detail / registration** (`EventDetailPage.jsx`): there is no "← Back to Discover". The stepper (Participants → Payment → Confirmed) has **no way back from Payment to Participants**. To change a selection you have to leave the page, which leaves a pending registration behind (see #4).
- **Book tickets:** "← Back to the event" appears only on the error/empty screen (`BookTicketsPage.jsx:291`). In checkout, "Release seats and start over" is the only way back. The payment step has none.
- The admin console is mostly fine (wizard Back button, "← All halls", "← Ticket Sales").
- The PRD asks for a breadcrumb on every screen (§15.1) and current/completed/upcoming steps in every workflow (SX-FR-301).
- **Fix:** add a shared breadcrumb/back component to the participant layout and a "Back" action on each stepper step.

### 4. Multiple pending payments — **Confirmed**
- Every click on **"Continue to payment"** creates a brand-new `pending` registration (`registrations/service.go:87`). Nothing reuses or replaces an earlier one. Going back, refreshing or reopening the event creates another one every time.
- Pending registrations **never expire**. `held_until` is written on a failed payment but nothing ever reads it, and no sweeper exists for registrations (unlike ticket holds).
- **My Events lists pending registrations as "Paid ₹X"** (`Frontend/src/pages/MyEventsPage.jsx:67`), with no "Complete payment" or "Discard" action. A family sees several "Paid" cards for money they never paid.
- **Fix:** allow one open pending registration per family and event (reuse it or replace it). Expire pending registrations after N minutes. In My Events, show the correct label and add Resume / Discard actions.

### 5. Multiple bookings per family — **Confirmed**
**Performer registrations:**
- Nothing stops the **same person being registered and paid for the same category many times**. `entries` has no unique `(person_id, event_category_id)` constraint, and the service never checks for existing entries.
- Each person can choose only **one** category per checkout, so entering one child in two categories takes two checkouts. That contradicts SX-FR-141.

**Ticket bookings:**
- The deployed (uncommitted) code caps **booked** seats at 10 per family per event (`tickets/logic.go:28`, `repository.go:282-292`). However:
  - The cap counts only `booked` seats, **not active holds**. A family can open several hold groups at once (10 seats each) and lock large parts of the hall for 15 minutes plus the payment grace period, without paying.
  - There is no limit on the number of separate bookings, only on the seat total.
- **Fix:** add a unique index on active entries for `(person_id, event_category_id)` and a service-level check. Include held seats in the per-family cap, or allow one live hold group per family per event.

### 6. Participation cancellation not happening — **Confirmed: the feature doesn't exist**
- `registrations.status` allows `cancelled`, but **no code path ever sets it**. No participant endpoint or button cancels a registration or entry, and no Event Admin or Ops action does either.
- **Deleting a person in My People does not cancel their entries.** The person is only soft-deleted ("retained until event completes") while their entry stays active (`people/service.go:131`).
- The only admin path is Ops **hard-deleting a participant**, which runs `DELETE FROM entries` with no refund record or audit trail (`operationaladmin/participants.go:84`).
- Ticket bookings, by contrast, *do* have cancellation with reasons and an offline refund queue. The registration side has nothing comparable.
- **Fix:** mirror the ticket model. Add `POST /api/my/registrations/{id}/cancel` (whole registration or one entry) with a required reason and a cut-off date. File an offline refund item for Ops. Release the slot. Add the same action to the Event Admin participant screen. Write all of it to an audit log (SX-FR-006, SX-FR-154).

---

## 4. Other defects found while checking

| # | Defect | Evidence | Impact |
|---|---|---|---|
| A1 | **Event capacity is never enforced, and online sales don't count toward it.** `slots_filled` is incremented only by the admin *offline* participant path, so online paid registrations never move the capacity bar and an event can be oversold without limit. | `AdminBackend/internal/eventadmin/offline.go:119` is the only writer | High |
| A2 | **A pending registration is shown as "Paid".** | `MyEventsPage.jsx:67` | High (trust) |
| A3 | **Edits to an existing age group's fee are silently dropped** (same root cause as #2). | `EventWizard.jsx:117-127` | High |
| A4 | **The client chooses whether a payment succeeded** (`success: true`). Fine for a demo, but must not survive the gateway integration. | `payments/service.go:84` | Blocker for real money |
| A5 | **Production runs in dev mode.** OTPs are shown on screen, which implies `APP_ENV` isn't `production` on the server, so other `AppEnv != "production"` shortcuts are probably live too. | sign-up OTP returned by the API | High |
| A6 | **The live deployment was built from uncommitted code.** What runs in production isn't in git. If the VM is lost, it can't be rebuilt reliably and there's nothing to roll back to. | `git status`: 17 modified files and untracked `deploy/` | High (process) |
| A7 | **No rate limiting** on login, OTP, registration or hold endpoints. | no limiter in either API | High once public |

---

## 5. What's missing against the PRD (main gaps)

Grouped by PRD Phase 1 (MVP, "Must") first, since that is the bar for launch. Super Admin was deliberately left out of scope.

### Phase 1 — MVP gaps

| PRD area | Requirement(s) | Current state |
|---|---|---|
| **Judging & scoring** (§8.7) | SX-FR-160–166: judge queue, rubric scoring, live and online review, conflict-of-interest checks, aggregation, offline-tolerant judge panel | **Not built.** Judges exist only as master data. Rubrics are display text on the event page. There is no judge login, no score entry and no aggregation. |
| **Leaderboards & results** (§8.8) | SX-FR-170–172: real-time leaderboard, draft → reviewed → published results, tie-breaks | **Not built.** Winners are declared by hand when the Event Admin issues certificates. |
| **Authentication** (§8.2) | SX-FR-110–112: real OTP, email + password, forgot/reset password, lockout | Phone + password only. OTP mocked, no reset flow, no lockout, no Google login. |
| **Onboarding** | SX-FR-113: guided onboarding (role, art form, level, location) | Not built. Sign-up takes only phone, name and password. |
| **Profiles & portfolios** (§8.3) | SX-FR-120–122: art forms, level, consent flags, portfolio uploads | People records hold name, DOB, gender, school, city and guru only. No portfolio, no consent flags. |
| **Registration types** (§8.5) | SX-FR-140–143, 147: duet/group/school/NGO entries, several categories per person per checkout, bulk import, online-submission media | Solo only, one category per person per checkout. No group, no bulk import, no media upload for online mode. |
| **Payments & finance** (§8.6) | SX-FR-150–154: gateway, GST invoices, reconciliation, refund policy | Mocked (B2). No invoices, no registration refunds. |
| **Certificates** (§8.9) | SX-FR-180–181: auto-generated PDF, unique ID + QR, public verification | A certificate code exists, but the certificate image is uploaded or linked by hand. No auto PDF, no QR, no verify endpoint. |
| **Notifications** (§8.12) | SX-FR-210–211: in-app, email, SMS, WhatsApp; triggers for registration, payment, results | In-app event notices only. No email, SMS or WhatsApp provider and no automatic triggers. |
| **RBAC** (§6) | SX-FR-001–006: Participant, Parent, Faculty, Judge, Sponsor, Vendor and other roles; **audit log of privileged actions** | Two admin roles plus family accounts. **No audit log anywhere.** |
| **Event lifecycle** | SX-FR-131, 137: rounds with advancement rules; Draft → Published → Live → Completed → Archived | Rounds are descriptive text. Status moves exist but have no controlled transitions or advancement. |
| **Discovery** (§8.1) | SX-FR-101–102: filters by art form, age, date and fee; status badges such as "Closing soon" and "Results out" | The API supports query, city, mode, status, max fee and rounds. No art-form or age filters, and only some badges. |
| **Child data protection** | SX-NFR-022: parental consent, restricted visibility for minors, DPDP compliance | No consent capture or record. (Aadhaar collection is correctly switched off for the demo.) |
| **Localization** | SX-NFR-040: English plus Hindi and other Indian languages | English only. |
| **Reliability & ops** | SX-NFR-010–012, 060: 99.9% uptime, backups with RPO/RTO, monitoring and alerting | Single VM, no documented automated backups, no monitoring or alerting. |

### Phase 2 / 3 — not yet started (expected)
School/NGO bulk registration and sponsored slots, sponsor dashboard, dispute/appeal workflow, certificate verification portal, broadcast messaging, content moderation queue, AI features, live streaming, SSO with Academy and Orchestra.

### Built beyond the PRD
The seat-map designer and reserved-seat ticketing, with ordered row locks, time-based hold expiry and an idempotent confirm, are solid. They aren't in the PRD and add audience revenue the P&L now records. Venue (hall), vendor, crew, sponsor master data and the event P&L partly cover §8.10–8.11 already.

---

## 6. Recommended order of work

1. **Close abuse paths before more people use the demo:** registration dedupe (#5), one pending registration per family/event plus expiry (#4), holds counted in the seat cap, rate limiting (A7), correct "Pending" label (A2).
2. **Fix the admin data bugs:** category update endpoint and wizard save (#2, A3), capacity counting and enforcement (A1).
3. **UX basics:** explicit Logout and 401 handling (#1), back/breadcrumb navigation (#3).
4. **Cancellation for registrations** with an offline refund queue and an audit log (#6).
5. **Unblock real launch:** SMS OTP plus reset password (B1); payment gateway with webhooks, invoices and refunds (B2); run production with `APP_ENV=production` (A5).
6. **The PRD's core missing loop:** judging → leaderboard → results → auto certificates. Without it, the "Perform → Get judged → See results" half of the product loop doesn't exist yet.

**Process notes** (these keep the fixes above from regressing):
- Commit the deployed working tree and tag it as the release (A6).
- Deploy only from tagged commits on `main` after a PR review.
- Add CI running `go test ./...` for both backends.
- Each fix above should ship with a unit test in the existing `*_logic_test.go` / `service_test.go` style.
