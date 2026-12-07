# StageX implementation plan for Claude or Agy

**Outcome.** Deliver registration fees and seat payments on stagex.ai. The site goes online for merchant review with public collections closed. Opening sales is a later release decision.

**Working agreement.** Read the adjacent 2026-12-07-stagex-launch.md for business decisions and sources. Work on feat/razorpay-checkouts in the payment worktree. Inspect the actual HEAD, git status, staged and unstaged diffs, PAYMENT-HANDOFF.md and RAZORPAY-GUIDE.md first. Preserve local checkout edits and keep private files out of commits. Follow the project’s AGENTS.md, including AWS and secret-handling instructions, before any account or credential work. Obtain merchant confirmation of who sells and receives settlement for both products. If third-party organizers receive payouts, revisit the merchant model before implementing that dependency.

**Checkpoint record.** After each checkpoint, record its status (passed, partial or blocked), tested revision and working-tree changes, tests run and skipped, redacted evidence, and outstanding action with owner. Review the diff and checkpoint only relevant files in git. A skipped external test stays open while independent local work continues. Use disposable PostgreSQL 16 data for integration tests. Run migrations against both an empty database and a copy with representative legacy rows.

## Checkpoint 1 — Complete the checkout implementation

- [x] Baseline both purchase journeys. From Backend run `go test -v -p 1 ./...` with STAGEX_TEST_POSTGRES_URL set. Inspect output for skipped integration cases. From Frontend run `npm ci && npm test && npm run build`.
- [x] Trace order creation, browser verification and webhook completion through Backend/internal/payments, Backend/internal/tickets and Backend/cmd/server/checkout_integration_test.go. Preserve existing coverage. For each missing case write the failing test first. Bind the purchase to its family and stored order, verify server-priced amount, currency, signature and captured status, and make repeated notifications fulfill once. Route captured but unfulfillable payments to a traceable refund exception.
- [x] Implement explicit test/live mode validation and a separate server-side switch for new collections, closed by default. Wire Backend/internal/config/config.go, the order endpoints, Frontend/src/utils/checkout.js, PaymentActions.jsx and deployment examples together. Closing sales must leave webhook processing and reconciliation available. Keep review pricing visible without acquiring real inventory.
- [x] **Pass when** both flows pass database-backed success, failed/dismissed checkout, retry, duplicate delivery, lost browser and late capture cases. Assert stored status, seat/entry allocation and exception count. Exercise mismatched credentials, closed order creation and callback completion while closed. Record exact commands and results.

### Checkpoint 1 record

**Status: passed (local, simulated gateway).** Recorded 2026-12-07.

- **Tested revision:** `89bbfd1` *Complete checkout: refund exceptions, mode checks, sales switch*, on top of `1eb1b60` *Prefill Razorpay Checkout with the signed-in buyer* (the pre-existing uncommitted prefill edits, committed unchanged and tested in isolation: 13/13 frontend tests and the build). Working tree at test time: clean apart from untracked `RAZORPAY-GUIDE.md` and `docs/superpowers/`. The baseline was `e8ae033` plus those four modified files.
- **Instructions followed:** the repo has no `AGENTS.md`. The AWS and secret rules in the two `CLAUDE.md` files were applied. No AWS call or credential access was needed or made in this checkpoint.
- **Database:** a disposable `postgres:16-alpine` container, `stagex-ckpt1-testdb`, on 127.0.0.1:55432 (PostgreSQL 16.16). The fixture container `stagex-merchant-acceptance-db` was not touched. Each test migrates and drops its own schema.

**Reproduced before fixing (on `e8ae033` + working tree, new tests in `Backend/cmd/server/checkout_integration_test.go`):**

| Case | Before | After |
|---|---|---|
| Second capture on a paid registration order | webhook HTTP 503 forever, no refund record | 200, one `payment_exceptions` row, registration stays paid |
| Capture after the registration was cancelled | webhook 503 | 200 + one exception; browser callback gets `409 refund_due`, no second row |
| Second capture on a confirmed seat booking | webhook 503 | 200 + one exception, seat sold once |
| Late capture after the seat was resold | booking cancelled with refund due, but no gateway-searchable record | also one exception; rival keeps the seat |
| Browser callback for an authorized but uncaptured payment | HTTP 500 | `409 payment_pending`; webhook later completes it once |

**Files changed (`89bbfd1`):** migration `010_payment_exceptions.sql`; new packages `Backend/internal/paymentexceptions` and `Backend/internal/platform/sales`; `payments`, `tickets`, `registrations` (gate and quote endpoints); `platform/razorpay` (typed capture errors, webhook ack rules); `config` (`RAZORPAY_MODE`, `PAYMENT_COLLECTIONS`); `cmd/server/main.go`; AdminBackend `operationaladmin/paymentexceptions*.go` and `bookings.go` (exception queue, Ticket Sales sync); Frontend `checkout.js`, `PaymentActions.jsx`, `utils/sales.js`, `endpoints.js`, both purchase pages; tests; `Backend/.env.example`, `deploy/.env.prod.example`, both compose files, `README.md`, `Backend/docs/openapi.yaml`.

**Commands and results on `89bbfd1`:**

| Command | Result |
|---|---|
| `cd Backend && go vet ./... && STAGEX_TEST_POSTGRES_URL=postgres://postgres@127.0.0.1:55432/postgres?sslmode=disable go test -v -p 1 -count=1 ./...` | 127 PASS, 0 SKIP, 0 FAIL |
| `go test -race -p 1 ./cmd/server ./internal/payments ./internal/tickets ./internal/platform/razorpay` (same DB) | pass |
| `cd AdminBackend && go vet ./... && go test -count=1 ./...` | pass |
| `cd Frontend && npm ci && npm test && npm run build` | 15/15 pass, 0 skipped; build OK |
| End-to-end script (scratchpad `e2e-ckpt1.sh`) with both real binaries on a fresh database | see evidence below |
| Startup with mismatched credentials (real binary) | refused, no secret in output |
| `Backend/scripts/booking_smoke.sh`, `AdminBackend/scripts/seatmap_smoke.sh` (mock, collections open, `SEAT_HOLD_TTL=45s`) | 96 pass / 38 fail and 90 pass / 2 fail, **identical on baseline `e8ae033` binaries**: pre-existing, see outstanding |

DB-backed cases that ran (all PASS, none skipped): `TestBothCheckoutRoutesUseOneMerchant`, `TestRegistrationCheckoutLifecycle`, `TestBookingCheckoutLifecycle`, `TestRegistrationSecondCaptureFilesOneException`, `TestRegistrationCaptureAfterCancellationFilesException`, `TestBookingSecondCaptureFilesOneException`, `TestBookingLateCaptureAfterResaleIsTraceable`, `TestAuthorizedButUncapturedPaymentIsPending`, `TestClosedCollectionsBlockNewPurchasesButSettleInFlight`, `TestBookingRequiresItsOwnOrder`, `TestBookingVerifiedCaptureAndReplay`, `TestSweptBookingCaptureCreatesOneRefund`, `TestComplimentaryBookingUsesStoredZeroAmount`, `TestLateCapturePreservesReplacementHold`.

Coverage against the pass criteria, for **both** flows: success (browser), failed attempt (`payment.failed` ignored, purchase unchanged), dismissed checkout (frontend test: no server call) and retry (same order reused, one gateway order), forged signature (400), another family (404), lost browser (webhook alone completes), duplicate and reordered delivery (fulfilled once), late or pending capture, and closed sales (new purchases `403 sales_closed`; verify and webhook still complete in-flight orders; quotes return ₹2 and acquire nothing). Each case asserts stored status, seats sold or entries, and the exception count. Mismatched credentials are covered by config unit tests and the real-binary startup check.

**Redacted payment evidence (simulated gateway, no merchant contact):** the local Razorpay fixture numbers orders `order_f1`, `order_f2` in creation order. Registration ₹2 → `order_f1` (200 paise INR) → `pay_f1` captured → `payments.status=success, payment_id=pay_f1`, registration `paid`, 1 entry. Seat A1 ₹2 → `order_f2` (200 paise) → `pay_f2` via webhook only → booking `confirmed`, 1 seat `booked`. **No order or payment exists in the merchant's Razorpay sandbox; that is checkpoint 2.**

**End-to-end (fresh DB `ckpt1_e2e`):**
- Migrations 001–010 applied.
- `GET /api/payments/status` with default config returned `collections=closed, mode=mock`.
- With legacy rows (paid mock registration, cancelled late-capture booking with `pending_offline` refund) and the schema reset to pre-010, 010 applied and row counts were unchanged (1/1/1/1).
- Admin queue: an Event Admin gets 403. Ops search by phone returned 2 rows and by booking reference 1. Refunded without a ref → 400; with ref → 200 (`resolved_by ops@stagex.test`). Re-close without reopening → 409.
- Ticket Sales sync: refunding the booking exception set the booking refund `completed`. Reopening at Ticket Sales reopened the exception, and completing it there marked the exception `refunded` by `ticket-sales`.

**Outstanding:**

| Item | Owner |
|---|---|
| Checkpoint 2 (merchant sandbox): needs approval to create `stagex/test/razorpay` (or an existing secret reference), merchant Test Mode webhook configuration, and an authorized isolated HTTPS test endpoint | User / merchant owner |
| Confirm who sells and receives settlement for both products (single-merchant assumption) | Merchant owner |
| Smoke scripts: `req()` uses `${4:-${TOKEN:-}}`, so an "anonymous" request reuses buyer A's token (the API itself returns 401, verified), and `holdMinutes` reads 0 when `SEAT_HOLD_TTL<1m`. The cascade explains the 38 + 2 failures. Fix in checkpoint 4, where the smoke scripts are rerun | Developer (Claude) |
| Ops UI page for the payment-exception queue (API exists and is tested); build alongside registration refunds in checkpoint 3 | Developer (Claude) |
| Registration late capture after **expiry** cannot occur yet (registrations do not expire); covered once checkpoint 3 adds expiry, using the same exception path | Developer (Claude) |
| `deploy/docker-compose.prod.yml` runs `admin-api` with `APP_ENV: development` (relates to A5); review in checkpoint 4 or 5 | Developer (Claude) / owner for deployment |
| `RAZORPAY-GUIDE.md` §8 ("code changes needed before Live Mode") is now outdated; it is the user's untracked guide, left unedited. It also contains a test-buyer password, so keep it out of git | User |
| Production `RAZORPAY_MODE` must now be set explicitly when `PAYMENT_PROVIDER=razorpay`, or the API refuses to start | Whoever deploys |

## Checkpoint 2 — Prove both payments in the merchant sandbox

- [ ] On an authorized, isolated HTTPS test deployment configure the merchant Test Mode and signed payment.captured delivery to /api/payments/webhook. Use disposable inventory and label all test confirmations. Reuse the private ₹2 fixtures or recreate them in isolated data.
- [ ] Through the normal UI, complete one ₹2 registration and one ₹2 seat purchase. Close the browser after gateway payment for one purchase to exercise recovery. Compare each StageX purchase, gateway order and payment reference, captured amount of 200 paise, entitlement and admin record. Check a canceled attempt leaves the purchase unpaid and retry succeeds once.
- [ ] **Pass when** the merchant’s Test dashboard and StageX agree on both captures and webhook recovery. Record redacted references, delivery status and timestamp. If credentials, fixture access or a public callback are pending, identify the owner and continue checkpoint 3. Simulated tests alone leave this checkpoint open.

**Checkpoint 2 status: open, blocked on access (2026-12-07).** No merchant sandbox order or payment has been created. Prerequisites, each with its owner:
1. **User:** approve creating `stagex/test/razorpay` in account `111708095958` (`ap-south-1`) from the existing Test key pair, or name an existing secret reference. Credentials are resolved at runtime only (`asm-exec`), never read into chat or files.
2. **User:** authorize an isolated HTTPS test endpoint (e.g. a test API subdomain). Razorpay rejects localhost and common tunnel hosts.
3. **Merchant owner:** configure Test Mode `payment.captured` delivery to that endpoint's `/api/payments/webhook` with a distinct webhook secret.

The deployment needs `PAYMENT_PROVIDER=razorpay`, `RAZORPAY_MODE=test`, and `PAYMENT_COLLECTIONS=open` on the isolated test deployment only. Use disposable ₹2 inventory. Work continues with checkpoint 3.

## Checkpoint 3 — Fix registration, inventory and refund defects

- [ ] Map report IDs #2–#6 and A1–A3 in docs/StageX-gap-analysis.md to current reproductions. In Backend/internal/registrations, implement draft reuse, expiry, resume/discard and active person/category uniqueness where missing. In MyEventsPage, EventDetailPage and BookTicketsPage fix status labels and step navigation. Preserve in-flight payments when users go back.
- [ ] Audit existing duplicates and expired holds before adding constraints. Use transactional enforcement across online registrations and AdminBackend/internal/eventadmin/offline.go for shared capacity. Count active holds plus confirmed seats for the ten-seat family/event cap. Preserve paid history during migration and surface conflicting legacy rows for resolution.
- [ ] Verify and repair event-to-venue mapping. Trace the existing event/hall association through AdminBackend/internal/operationaladmin/eventops.go and the admin assignment UI. Assign a venue to an in-person event, save, reload and verify the participant event detail displays the assigned venue and booking opens its seat map. Test two events with different halls, an online-only event, and an existing event without an assignment. If holds or bookings already exist, prevent reassignment from silently moving or invalidating them. Record the event and hall fixture IDs and the admin, public detail and booking results as checkpoint evidence.
- [ ] Persist type/fee edits via AdminBackend/internal/eventadmin/categories.go and EventWizard.jsx. Protect existing purchases and reject incompatible changes after entry. Verify each advertised solo/duet/group and multi-category option. Get the owner’s launch catalogue decision where a format needs new support.
- [ ] Implement registration cancellation and Ops refund tracking against the approved policy. Record reason, actor, eligibility, amount and gateway reference. Release capacity once. Ensure admin participant removal preserves financial history. Keep refund-due visible until Ops records completion.
- [ ] **Pass when** refresh/double-click yields one payable draft, two buyers racing the last place yield one allocation, two tabs respect the family cap, a category edit survives reload and existing orders keep their price. Exercise eligible, ineligible, repeated and wrong-family cancellation plus capture racing expiry. Match My Events, inventory and Ops records after each case.

### Checkpoint 3 record

**Status: all six slices implemented and verified (2026-12-07); browser walkthrough and two owner decisions outstanding, see "Checkpoint 3 status and next actions".** Database: a disposable `postgres:16-alpine` container, `stagex-ckpt3-testdb`, on 127.0.0.1:55433 (PostgreSQL 16.16). `stagex-merchant-acceptance-db` and `stagex-ckpt1-testdb` were not modified (read-only check: neither had 011 applied, so the untracked 011 could still be revised). `STAGEX_TEST_POSTGRES_URL=postgres://postgres@127.0.0.1:55433/postgres?sslmode=disable`.

**Report-ID mapping:** #4 (stacked pending drafts, never expire) → slice 1; #5 (same person twice / hold cap) → slice 1 (entries), slice 2 (seats); A1 (capacity ignores online sales, no enforcement) → slice 1; A2 ("Paid" label on pending) → slice 1 (API) + slice 3 (UI); #3 (no back navigation) → slice 3; #2/A3 (category type/fee dropped) → slice 5; #6 (no registration cancellation) → slice 6.

#### Slice 1: drafts, expiry, discard, uniqueness, shared capacity: passed (`34aaae0`)

Resumed from interrupted, uncommitted work: migration 011 and `registration_drafts_test.go` existed, and the harness gained `serve/status/list` plus My Events routes, but no service code used them.

| Run | Result |
|---|---|
| Six draft tests on `74617cf` + interrupted edits (`go -C Backend test -v -p 1 -count=1 -run '<six>' ./cmd/server`) | all 6 **ran** (none skipped), all 6 **FAIL**: second click made a new draft; draft held no slot; late capture without room was marked paid; duplicate person accepted; race gave `[201 201]`; My Events said `pending` for an expired draft |
| Same six after the fix | 6/6 PASS. One test-fixture fix: the coupon's `valid_from` defaulted to the DB clock, which leads the API host's clock (Colima VM), so it read "not yet valid"; backdated in the fixture |
| New `TestOfflineAndOnlineShareCapacity` (replays the offline.go transaction holding the lock while an online draft waits; commit → 409, rollback → 201) | PASS |
| `go -C Backend test -race -p 1 -count=10 -run 'TestLastSlotRace…|TestOfflineAndOnline…|TestRepeatedContinue…' ./cmd/server` | pass, 10/10 |
| `go -C Backend vet ./...`, `STAGEX_TEST_POSTGRES_URL=… go -C Backend test -p 1 -count=1 ./...` | pass (16 DB-backed tests in cmd/server plus tickets DB tests; 0 skipped) |
| `go -C AdminBackend vet ./...`, `go -C AdminBackend test -count=1 ./...` | pass |
| Migration 011, scratchpad `ckpt3/verify_011.sh`: (a) empty DB 001→011; (b) 001→010, representative legacy rows, then 011 | (a) applies; seed figures unchanged (128/200, 44/120). (b) counts 6 regs / 6 entries / 4 payments / 3 paid / 1 exception and ₹6.00 paid total **identical before and after**, statuses unchanged; `slots_prefilled` 128 (=129 − 1 offline); shared occupancy 132 (adds 2 paid online entries previously uncounted + live held draft); 2-day-old pending → expired, held keeps `held_until`; the legacy paid duplicate is listed in `v_registration_conflicts`, nothing deleted |

**Fix found during verification:** the interrupted 011 backfill subtracted *all* paid entries from the legacy counter, which only ever counted offline entries; it now subtracts offline-backed entries only.

**Behaviour now:** one payable draft per family/event (same selection → same draft and same open order; changed selection → old draft `discarded`); `expires_at` by clock (`REGISTRATION_DRAFT_TTL`, 15m); `DELETE /api/registrations/{id}` (idempotent, 404 other family); `409 already_registered`, `409 event_full`, `409 draft_expired`; late capture after expiry honoured only if places re-claimable, else one `payment_exceptions` row; every occupancy path takes `stagex_lock_event_capacity` before row locks; `events.slots_filled` no longer written, readers use `v_event_capacity`.

**Open from slice 1:** Ops screen for `v_registration_conflicts` (built with the refund queue, slice 6). Admin registration counts (`oversight`, Event Admin dashboard) still count drafts; fixed with slice 6.

#### Slice 2: ten-seat family cap across holds and bookings: passed

The cap counted only `booked` seats. It now counts booked seats plus the family's live holds on other seats, judged by `tickets.Availability` (time + payment grace, gotcha 12) through the new pure `LiveHoldsOf`; refusal is `409 seat_limit`. The existing per-family advisory lock serializes a family's parallel holds.

| Run | Result |
|---|---|
| New DB tests `TestFamilySeatLimitCountsLiveHolds` (two tabs; re-hold own seats; other family unaffected; lapse frees allowance), `…CountsBookedPlusHeld` (9 booked + 1 held = limit), `…ParallelTabs` (6 + 6 at once) | 3/3 PASS. Red check: with the hold count disabled all 3 FAIL (second tab 201, 11th seat 201, parallel `[201 201]`) |
| `go -C Backend test -race -p 1 -count=10 -run TestFamilySeatLimitParallelTabs ./cmd/server` | pass 10/10 |
| Unit `TestLiveHoldsOfUsesTheTimeRule` (live, lapsed, in grace, grace over, other family, booked) | PASS |

Audit before constraints: no new database constraint was added (the cap is enforced under the lock), so no existing hold or booking can violate a migration; lapsed holds count as free by the clock rule.

#### Slice 3: participant status and navigation: passed (UI browser walkthrough pending)

My Events: Awaiting payment / Expired / Paid / Cancelled (never "Paid" for a draft), with Complete payment and Discard. Resume resubmits the listed selection; the server returns the same draft and open order. Event page: Back to Discover; Back from Payment keeps the draft; Discard; "places held until"; `draft_expired` drops back to step 0 with the selection intact. Booking: Back to the event; Back to seats keeps the hold (an unchanged selection skips re-claiming, a changed one is held first and then the old group released); Back to review keeps the booking. Back is hidden while a gateway payment is being verified.

| Run | Result |
|---|---|
| DB `TestResumeFromMyEventsReusesDraftAndOrder` (My Events data → same draft id, same order, one gateway order; discard hides it) | PASS |
| `npm --prefix Frontend test` | 18/18 pass (3 new in `test/registration-status.test.js`), 0 skipped |
| `npm --prefix Frontend run build` | OK |
| Browser walkthrough of these screens | **not yet run**: scheduled with the slice 5/6 UI so one session covers all participant and admin flows |

#### Slice 4: event-to-venue assignment: passed

Trace: `events.hall_id` (migration 002) is read by tickets, P&L and seat reports, but **no admin path wrote it**; `eventops.go` only reads `hall.base_rate`. Only seeded events had venues. Added `GET/PUT /admin/ops/events/{id}/venue` (Ops; Event Admin 403), pure rule `DecideVenueChange` (unit-tested, 8 cases), an Ops event hub "Venue" tab, and participant `venue` + `seatsAvailable` on event detail. Reassignment is refused while the current hall has live holds (`OccupancyStatus`) or active bookings; the event row is `FOR UPDATE` in the change and `FOR SHARE` in `HoldSeats`, so they cannot interleave. Online events cannot take a venue, and seat map/holds refuse them.

End-to-end with both real binaries on fresh DB `ckpt3_e2e` (scratchpad `ckpt3/e2e_venue.sh`). Fixtures: hall A = seeded "Nehru Auditorium" (published, 478 seats), hall B = "Fixture Hall B" (published, 4 seats at ₹3); events X (on-stage, no venue), Y (on-stage), Z (online), seeded Nritya. IDs are regenerated per run; the last run's are in the script output.

| Case | Admin | Public detail | Booking |
|---|---|---|---|
| X before assignment | venue `hallId=''` | `venue=None, seatsAvailable=False` | seat map 404 |
| Event Admin assigns X | 403 | n/a | n/a |
| Ops assigns X → B, reload | 200; reload `('Fixture Hall B','published',locked=False)` | `('Fixture Hall B', True)` | seat map 200, hall B, 4 seats; hold B1 201 |
| Y → A (different hall) | 200 | `('Nehru Auditorium', True)` | seat map 200, 478 seats; hall-B seat on Y → 400 "not on sale for this event" |
| Z (online) → A | 400 | `venue=None, seatsAvailable=False` | seat map 404 |
| X → A with live hold | 409 `venue_locked`; venue `(locked=True, holds=1, bookings=0)`; same-venue re-save 200; hold still on hall B | n/a | n/a |
| Y → B with a confirmed booking | 409 "1 active booking(s) and 0 held seat(s)" | n/a | n/a |
| X → A after its hold lapsed | 200 | n/a | n/a |
| Seeded Nritya | n/a | `('Nehru Auditorium', True)` | n/a |

Other runs: `go -C AdminBackend vet ./...` + `test` pass; full Backend DB suite pass; `npm --prefix Frontend run build`, `npm --prefix AdminFrontend ci && run build` OK. `npm ci` reported 6 audit findings (2 moderate, 4 high) in the AdminFrontend lockfile: pre-existing, not changed here.

#### Slice 5: category type/fee edits: passed (`6e7d0bd`); catalogue decision open

Reproduced from code: `EventWizard.jsx` only added new rows and deleted removed ones; an edited row's type or fee was dropped, and there was no update endpoint. Added `PATCH /admin/event/categories/{ecId}` and pure rule `DecideCategoryEdit` (7 unit cases): type in solo/duet/group, fee ≥ 0, **type locked once anyone holds an active entry** (409 `category_in_use`), fee changeable any time and pricing future registrations only. Removal is refused once any entry ever referenced the category. Edits take the event capacity lock, so they serialize with new drafts. The wizard saves edited rows; a saved row's category and age band are read-only. The participant page shows each category's type.

End-to-end, both binaries, fresh DB `ckpt3_cat` (scratchpad `ckpt3/e2e_categories.sh`):

| Case | Result |
|---|---|
| duet ₹2 → solo ₹3 before entries; reload | 200; admin `('solo', 3)`; public `[('solo', 3)]` |
| Ops token on Event Admin route; type `trio`; fee −1 | 403; 400; 400 |
| R1 paid at ₹3 (mock); R2 draft + order at ₹3 | paid; order amount 3 |
| fee 3 → 5 after entries; solo → group; delete | 200; 409 `category_in_use`; 409 `category_in_use` |
| R1 after the fee change | `paid total=3.00 paid=3.00` |
| pay R2's open order after the fee change | 200 paid, `total=3.00 order=3.00` (existing order keeps its price) |
| public fee / new quote | `[('solo', 5)]` / 5 |

Option check: **solo** works end to end. **Multi-category** (one person in several categories in one checkout) is priced per entry (unit `TestEvaluateEligibility`, ec1 + ec2) and capacity counts each entry. **duet/group are labels only**: `participation_type` is not read by registration, so a "duet" entry registers one person at the per-entry fee with no partner or team. **Owner decision needed (catalogue):** either launch with solo categories only (hide duet/group in the wizard), or define duet/group pricing (per team or per person) and partner/team capture, which is new work. Until decided, do not publish duet/group categories.

#### Slice 6: registration cancellation and Ops refund tracking: passed against a provisional policy

**Provisional policy, pending merchant sign-off** (checkpoint 4 policy pages): only a paid registration is cancelled, whole registration only (no partial cancellation), family cut-off at the start of the event's first day (the same `tickets.EventNotStarted` rule ticket buyers get), refund = everything captured, made by hand and recorded by Ops. Ops may cancel after the cut-off. All of this sits in `registrations/cancel.go` (mirrored in `operationaladmin/registrationrefunds_logic.go`), so a different cut-off or refund amount is a one-place change.

Built: migration 012 (cancellation + refund columns on `registrations`, bookings vocabulary); `POST /api/registrations/{id}/cancel` + reasons endpoint; My Events Cancel / "cancellation closed: why" / refund status text; Ops "Refunds & Exceptions" screen with the registration refund queue (search by phone, order, payment id, registration id or refund ref; completion needs a refund reference; reopen allowed), the existing payment-exception queue (it had an API but no screen), duplicate entries from `v_registration_conflicts` with "Cancel this one", and Ops cancellation by id. Financial history: all three event deletion paths (Ops delete, Ops archive, Event Admin delete) now refuse with 409 `event_has_history` when an event has any payment order, paid/cancelled registration or booking; Ops participant removal is a soft delete (entries and certificates kept) and is refused while the person has a live entry in an event that has not ended. Admin registration counts, the Event Admin roster and both event reports now exclude drafts; certificates require an active paid entry.

| Run | Result |
|---|---|
| DB `TestCancelPaidRegistrationReleasesPlaceOnce` (eligible + repeated) | PASS: 200 `cancelled / pending_offline / 2`; filled 1 → 0; `cancelled_by=family`, reason and note stored; payment `pay_f1` kept; entry `cancelled`; repeat 409 `cannot_cancel` with nothing changed; My Events `cancelled`, refund pending ₹2, label "Change of plan"; the same person can enter again |
| DB `TestCancelRefusals` (wrong family, invalid, ineligible, draft) | PASS: rival family 404; no reason 400; `other` without note 400; malformed id 404; event day 409 and My Events `canCancel=false` with a reason; unpaid draft 409; nothing written |
| DB `TestCaptureRacingCancellation` (second capture webhook in parallel with the cancel, ×5, then replay of the settled payment) | PASS: always `cancelled`, exactly 1 exception (`pay_dup`), refund 2 (first payment only), filled 0. `-race -count=10`: 10/10 |
| Capture racing **expiry** | covered by slice 1 `TestCaptureAfterDraftExpiry` (still passing) |
| Unit: `TestCanCancel` (8), `TestValidateCancelRequest`, `TestRefundFor`, `TestServiceCancelValidatesBeforeTheDatabase`; admin `TestValidateRegistrationCancel` (6), `TestValidateRegistrationRefund` (7) | PASS |
| `npm --prefix Frontend test` | 19/19 pass (1 new), 0 skipped; both frontend builds OK |
| Full `go -C Backend test -p 1 -count=1 ./...` with the DB; `go -C Backend vet ./...`; `go -C AdminBackend vet ./...` + `test ./...` | pass |
| Migration 012, scratchpad `ckpt3/verify_012.sh`: (a) empty 001→012; (b) 001→010 + slice 1 legacy rows + 011, snapshot, 012, snapshot | (a) applies. (b) registrations by status, entries, payments and `v_event_capacity` **identical before and after**; all 6 legacy rows `not_applicable` with empty cancellation fields. The one legacy `cancelled` row has 0 captured payments |

End-to-end, both binaries, fresh DB `ckpt3_ref` (scratchpad `ckpt3/e2e_refunds.sh`; event X ₹3, children P1–P3, R1/R2 paid, R3 draft):

| Case | Result |
|---|---|
| Counts with 2 paid + 1 draft | EA dashboard 2, EA event list 2, Ops oversight 2, EA roster `['paid','paid']` (capacity still 3: the live draft holds its place, by design) |
| Family cancels R1; repeats | 200 `('cancelled','pending_offline',3)`; 409 `cannot_cancel`; filled 3 → 2 |
| Ops queue | due list has R1 with amount 3, provider, order ref, reason, `family`; phone search 1, unknown 0; Event Admin 403 |
| Record refund | no ref 400; `rfnd_fx1` 200 `('completed','rfnd_fx1','ops@stagex.test')`; again 409; family sees `('cancelled','completed','rfnd_fx1','family')` |
| Event day | family cancel R2 409 "the event has started…"; Ops cancel R2 200 `pending_offline 3`; again 409; Ops cancel draft R3 409; family sees `cancelledBy=ops` (admin email never shown) |
| Deletions | Ops delete X 409 `event_has_history`; Ops archive 409; EA delete 409; 3 registrations and 2 payments kept; EA delete of an event with no money 200 |
| Participant removal | P3 (live draft) 409 `participant_has_entries`; P1 200 → `deleted_at` set, 1 entry kept; unknown id 404 |
| Conflicts / exceptions | legacy duplicate for P2 listed `('Child Two', 2, ['paid','paid'])`; Ops "cancel this one" 200 (`not_applicable`: fixture had no payment); list empty after. Exception `pay_fx` found by search, marked refunded `rfnd_fx3` 200 |

**Production audit to run before deploying 012** (read-only, owner: whoever runs the release): `SELECT r.id FROM registrations r WHERE r.status='cancelled' AND EXISTS (SELECT 1 FROM payments p WHERE p.registration_id=r.id AND p.status='success')`. Any row is a legacy cancellation with captured money that 012 marks `not_applicable`; Ops must set its refund state by hand.

### Checkpoint 3 status and next actions

**Status: implementation complete and verified by automated and API end-to-end tests; checkpoint not yet passed.** Pass-criteria mapping: one payable draft (slice 1), last-place race (slice 1), two tabs vs family cap (slice 2), category edit survives reload and existing orders keep their price (slice 5), eligible / ineligible / repeated / wrong-family cancellation and capture racing expiry and cancellation (slices 1 and 6), My Events, inventory and Ops records matched after each case (tables above).

Outstanding, in order:

1. **Browser walkthrough** of the slice 3–6 screens (participant: My Events statuses, resume, discard, cancel, Back links on registration and booking; admin: Venue tab, wizard type/fee edit, Refunds & Exceptions). Owner: engineering (next session). Needs the stack running (Colima) or both Vite dev servers against the test binaries.
2. **Apply the client-supplied Cancellation & Refund Policy** (local source: `~/Downloads/IIG StageX .pdf`, sections 2–10, reviewed 2026-12-07). The current event-day cutoff is provisional and conflicts with the supplied policy. For registrations and seat bookings, measure 48 hours from successful payment to original request submission, including support requests reviewed later. Eligible verified payments receive a full refund through the original payment method, with notification on initiation. The policy gives no fixed bank settlement time. Cover the window boundary, delayed review, organizer cancellation (full refund), rescheduling notices/options, and separate review of failed, duplicate or unauthorized transactions. Preserve the policy applicable at payment. Align both purchase flows, Ops, tests and the checkpoint 4 public policy page. Use the support intake details in section 4 and the entity/contact details in section 10 (info@iigstagex.ai, +91 9090030088). Owner: engineering for implementation and evidence, merchant/Ops for publication sign-off and operational ownership. The PDF names iigstagex.ai while checkpoint 5 names stagex.ai. Confirm the intended public domain with the owner before deployment.
3. **Catalogue decision**: solo-only launch, or define duet/group (slice 5). Owner: business owner.
4. Pre-existing, not addressed here: 6 npm audit findings in the AdminFrontend lockfile; `AdminBackend/scripts` PowerShell smoke scripts (checkpoint 4); event start dates are compared at UTC midnight, the same as ticket cancellation (an IST cut-off would be 05:30 IST); flag with the policy decision.

Checkpoint 2 remains open (merchant Test Mode evidence for both purchases; owner: merchant account holder).

#### Item 2 record: client Cancellation & Refund Policy applied (2026-12-07)

**Status: implemented and verified against the PDF; publication sign-off, effective date and public domain remain with their owners.** The PDF itself is client material and is not committed. Item 1 (browser walkthrough) follows below.

What changed, by policy section:

| PDF | Implementation |
|---|---|
| §2, §3: 48 hours from the date and time of successful payment | Pure rule in `refundpolicy` (Backend and an identical AdminBackend copy): deadline = payment + window, **inclusive**; the event date is no longer an input. Registrations and bookings both use it. Family self-service only inside the window, judged on the **database clock** (`now()` read with the row), which also stamped the payment time. |
| §4: request via support; eligibility on original submission, not review | Ops "Record a cancellation request" (`/ops/refunds`), for a registration (id) or seat booking (id or `SX-` reference): channel email/phone/other plus the **original submission time** (IST), `POST …/cancel/preview` shows the server's decision without writing, then `POST …/cancel`. Rejects a request time in the future or before payment. The intake checklist is shown in the dialog. |
| §5: initiated through the original payment method, notified on initiation, no fixed settlement time | All "processed offline / not returned to your payment method" wording replaced (My Events, My Bookings, booking refund message, late-capture notice, Ops screens). Ops records "Refund initiated" with the Razorpay refund id; the family's page then reads "initiated to your original payment method … your bank or payment provider decides when it arrives". Notification is the in-app status only (see open items). |
| §6: failed/duplicate/unauthorised payments outside the 48-hour rule | Unchanged `payment_exceptions` queue, now captioned with §6. Unauthorised transactions on a valid purchase use basis `statutory`. |
| §7: cancellation by IIG StageX gives a full refund | Basis `organizer_cancellation`: always a full refund. |
| §2/§8 "except where required by law" | Basis `statutory`: full refund, the legal ground required in the note. |
| §9: terms in force at payment apply | Migration `013_refund_policy`: `refund_policies` (seeded `iig-2026-12-07`, 48h, effective 2026-12-07 00:00 IST), and triggers stamp version + window on the row when it becomes paid/confirmed (every payment path). Legacy purchases keep NULL terms: self-service refuses ("contact support"), and an Ops customer request returns `409 policy_review` (organizer or statutory bases still work). |
| §10 and §4 contact details | Public page `/policies/cancellation-refunds` (PDF text verbatim, plus a short summary); footer link and support email/phone on every page; the 48-hour terms and policy link shown above every paying control on both checkouts (`PaymentActions`). |

Every decision is recorded on the purchase: `refund_requested_at`, `refund_request_channel` (self_service/email/phone/other/organizer/statutory), `refund_basis`, `refund_decision` (explanation), and for bookings `cancelled_by_admin` (staff-only; the buyer API never returns an admin email: checked).

| Run | Result |
|---|---|
| `go -C Backend test -count=1 ./internal/refundpolicy` (and the AdminBackend copy) | pass: 1s, **exactly 48h (refund)**, **48h + 1s (none)**, 5 days; organizer/statutory after the window; request before payment; unknown basis; legacy → review; review time irrelevant; self-service message |
| `go -C Backend test -count=1 ./internal/tickets ./internal/registrations` | pass, incl. `TestOldEventDayCutoffNoLongerDecides`: paid 1h ago for an event **today** → allowed (old rule refused); paid 5 days ago for an event **next month** → refused (old rule allowed) |
| New DB tests `cmd/server/refund_policy_test.go` (`STAGEX_TEST_POSTGRES_URL=…`): stamping on both purchase types; registration boundary 47:59:30 → 200 / 48:00:01 → 409 unchanged; booking boundary both ways (seat kept on refusal, released on cancel); old-cutoff wrong both ways for **registrations and bookings**; §9 terms kept after a fixture 24h policy is published; legacy → support | 6/6 PASS; `TestCancelRefusals` now refuses at 49h instead of on event day |
| Full `go -C Backend test -p 1 -count=1 ./...` with DB; `go -C AdminBackend vet ./...` and `test ./...` (`TestDecideOpsCancel`: 16 cases) | pass |
| `npm --prefix Frontend test` | 21/21 pass (refund wording, IST deadline, policy link on every paying path, none on free) |
| `npm --prefix Frontend run build`, `npm --prefix AdminFrontend run build` | pass |
| Scratchpad `ckpt3/e2e_policy.sh`, both real binaries, fresh DB, mock gateway, hall assigned by Ops | purchases stamped 5/5 and 2/2; family self-service after 48h → 409 for registration **and** booking with the event a month away; Ops preview at **paid + 48:00:00 → full refund ₹3**, at **paid + 48:00:01 → no refund**, preview writes nothing; **emailed at 47h, reviewed at 96h → full refund** (recorded requested = paid + 47h, channel email); phoned at 60h → cancelled, no refund, reason shown to family; organizer at 96h → full refund; validation 400s (future, before payment, no channel, statutory without ground), 409 repeat, 403 Event Admin, legacy → 409 `policy_review` / statutory 200; booking by `SX-` reference at 47h → full refund ₹2, seat B1 released (`available`, items `cancelled`), Ticket Sales shows it due; booking at 49h → no refund; unknown reference 404; paid just now for an event **today** → family cancel 200 full refund |
| Scratchpad `ckpt3/verify_013.sh`: (a) empty DB 001→013; (b) 001→012 with legacy rows and a legacy confirmed booking, then 013 | (a) applies, one policy row. (b) registrations/entries/payments/bookings/capacity **identical before and after**; legacy paid rows get `paid_at` from their captured payment and **no** policy; legacy booking unstamped; status re-writes never stamp legacy rows; a new draft is unstamped until paid, then stamped 48h |

Defect found and fixed during the e2e: the Ops booking cancel wrote the admin's email into `bookings.cancelled_by`, which migration 008 restricts to a role → HTTP 500. Now `cancelled_by='admin'` plus the staff-only `cancelled_by_admin`.

Design reading to confirm with the merchant: §4 says requests are made by contacting support; the app also lets a family cancel by itself inside the window (an in-app request, recorded with channel `self_service` and the same 48-hour rule). Pre-existing item 4's UTC-midnight remark no longer applies to cancellation (the event date is not used); it still applies to when seat sales close.

Open, with owners:
- **Publication sign-off** of the public page and checkout wording, and the **effective date** (the PDF has none; `013` and the page use 2026-12-07): merchant/Ops.
- **Public domain**: the PDF and page say iigstagex.ai, checkpoint 5 says stagex.ai: owner, before deployment.
- **Notification on initiation** (§5) is in-app status only; there is no email/SMS notifier yet: engineering, after the owner names the channel.
- **Rescheduling** (§7 "applicable refund options"): the options are not defined; Ops can use the organizer basis meanwhile: business owner.
- Catalogue scope (item 3): business owner. Merchant sandbox access (checkpoint 2): merchant account holder.

#### Item 1 record: walkthrough, API level only (2026-12-07)

**Status: still open for the visual check.** Browser tools were not available this session (the Chrome extension was not installed), so no screen was seen or clicked. What was run instead: scratchpad `ckpt3/walk_stack.sh` (both binaries on 8080/8081 against a fresh `ckpt3_walk` database, mock gateway, collections open, both Vite dev servers on 5173/5174), then `ckpt3/walk_api.sh`, which makes the same API calls the screens make.

| Step (screen) | Result |
|---|---|
| Direct load of `/`, `/discover`, `/policies/cancellation-refunds`, `/my/events`, `/my/bookings`, `/auth`; admin `/login`, `/ops/refunds`, `/ops/ticket-sales`, `/ops/events`, `/event/events` | all 200 (dev server; served-from-nginx refresh is a checkpoint 4 item) |
| Event Admin creates "Walkthrough Recital" (no venue), adds a category, publishes | 201 / 201 / 200; Ops Venue tab shows no hall |
| **Ops assigns Nehru Auditorium on the Venue tab**, reloads | 200; reload: Nehru Auditorium, map published, not locked |
| Participant signs up; Discover lists the event; event page | venue Nehru Auditorium, seats available |
| Seat picker | hall Nehru Auditorium, 478 sellable seats; seat P1 belongs to Nehru Auditorium's map (DB check) |
| **Participant selects and holds P1** | 201; seat reads `held_by_you`; Ops occupancy `held`; Venue tab now locked (1 live hold) |
| Booking, mock pay, confirm | confirmed `SX-JB9G56`; seat `booked`; My Bookings: Nehru Auditorium, `canCancel` true, policy `iig-2026-12-07`, deadline payment + 48h (IST) |

Script defects, not product defects: an inline JSON body (bash 3.2 quoting) made the first confirm 400, rerun with the body in a variable; the quote check read a wrong field name (the call returned 200).

Remaining for a person with a browser (owner: engineering or the user): log in as the walkthrough family (phone 9876511111, local fixture password in `ckpt3/walk_api.sh`) and check My Bookings' deadline text, the cancel dialog and the policy link; My Events statuses and Back links; the phone-width account menu; admin Venue tab, wizard type/fee edit, and the Refunds & Exceptions "Record a cancellation request" dialog (preview then confirm).

## Checkpoint 4 — Finish account flows and the Razorpay review pages

- [ ] Recheck #1, B1, A5 and A7 on the current auth implementation. Fix mobile logout in Layout.jsx and expired sessions in Frontend/src/api/client.js. Verify production signup and account recovery. Exercise rate limits on auth, OTP, registration and hold paths, including normal use by a family. Confirm production responses never expose development OTPs.
- [ ] Collect owner-approved identity, support contacts, fees, refund timelines, cancellation rules, digital delivery details and privacy practices. Add directly addressable public routes in Frontend/src/App.jsx for About, Contact, Terms, Privacy, Cancellation and Refunds, and Delivery/Fulfilment. Link them from the footer and link applicable terms from both checkout summaries. Use actual merchant details before publication.
- [ ] Publish the approved launch catalogue with organizer, date, location or online format, eligibility, registration fee, seat prices and total charges. Keep test fixtures isolated. Walk a reviewer from discovery through both summaries while public collections are closed.
- [ ] **Pass when** direct links and refresh work signed out on mobile and desktop, pricing matches server totals, support is reachable, a fresh family can sign up and recover access, and the merchant approves the displayed policies. Run both Go suites, both frontend builds, participant frontend tests and relevant booking/admin smoke scripts. Attach a disposition for every original report ID, including B2/A4 from checkout and A6 tracked in checkpoint 5.

### Checkpoint 4 record

**Status: started (2026-12-07).** Only the items that need no owner input have been worked.

#### #1 logout and expired sessions (participant app): implemented, browser check pending

Reproduced from code: the avatar logged out on first tap (hover tooltip only), and `theme.css` hides `.tabs` below 900px, so **phones had no navigation at all**; `api/client.js` ignored 401. Now the avatar opens an account menu (name, phone, the navigation on phones, explicit Log out; closes on navigation, outside tap or Escape). A 401 on an authenticated, non-`/api/auth/` call clears the token and dispatches `stagex:session-expired`. `AuthContext` forgets the family, so protected routes redirect to `/auth`, which shows "Your session has expired". A wrong-password 401 changes nothing. The JWT middleware returns 401 for missing, invalid or expired tokens (`Backend/internal/platform/auth`).

| Run | Result |
|---|---|
| New `test/session-expiry.test.js` (authenticated 401 → token removed, 1 event, `session_expired`; login 401 with a token stored → server message, token kept; signed-out 401 → no event; 403 is not expiry) | PASS; `npm --prefix Frontend test` 20/20, 0 skipped (not run against the old client, which had no 401 branch at all) |
| `npm --prefix Frontend run build` | OK |
| Browser check at phone width (menu navigation, Log out, expiry redirect) | **not yet run**: in the same walkthrough as checkpoint 3 |

Not changed: the JWT lifetime is still 30 days with no server-side revocation (the report's third point; a lifetime or refresh-token change is a product decision, owner: engineering lead). **AdminFrontend** `api/client.js` has the same missing 401 handling; it is outside #1 as written and is the next small engineering item.

**Next independent items:** rate limits on auth, OTP, registration and hold paths (A7); confirm production never returns dev OTPs (A5); port the `AdminBackend/scripts` PowerShell smoke scripts. **Blocked on the owner:** policy texts and merchant identity for the public pages, and the launch catalogue (checkpoint 3 slice 5).

## Checkpoint 5 — Deploy stagex.ai and hand off for review

- [ ] Before domain handover, compare the intended hosting target with deploy/docker-compose.prod.yml and both deploy/nginx configs. Prepare the release revision, migration order, persistent media, health checks, monitoring, backups and schema-compatible rollback. Rehearse restore and rollback on disposable infrastructure.
- [ ] With domain control and deployment authorization, configure DNS/TLS, redirects, API origins, CORS, Firebase authorized domains and callback URLs. Deploy the tested revision with public collections closed. Verify the running revision and check HTTPS, policy deep links, login, both summaries and callback routing externally. Repeat the closed-sales check via the API.
- [ ] **Pass when** the owner has the public site URL, individual policy URLs, two walkthroughs and a functioning support contact. Record the merchant’s actual Dashboard submission/status when available. Keep any requested sandbox walkthrough isolated and labeled. Website publication, submission and Razorpay approval each receive their own dated status.

## Checkpoint 6 — Enable live payments and reconcile

- [ ] Entry conditions are merchant account activation, verified website, agreed prices/refund ownership and explicit authorization for real charges. Configure separate live credentials and signed live webhook through the approved runtime workflow. Verify capture settings and enabled payment methods. Restrict initial collections to approved buyers.
- [ ] Run one authorized real purchase of each type. Compare each dashboard capture with the StageX order, admission/registration, customer receipt and admin report. Track the first settlement to the merchant bank and reconcile fees. Record the merchant owner’s decision on opening general sales.
- [ ] **Pass when** both purchases match end to end, first-settlement evidence is recorded and the owner has signed off. On a mismatch close new order creation, keep in-flight callbacks active, reconcile affected buyers and use the rehearsed rollback if needed.
