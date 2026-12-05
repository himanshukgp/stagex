# StageX payment handoff

Resume in `/Users/himanshu/PROJECT/stageX-payment-integration` on `feat/razorpay-checkouts`. Implementation commit **064956f** builds on the deployed demo branch. The neighboring `stageX` checkout is on Biswajit’s branch and contains private local files. The integration branch is local. GitHub’s release branch is `main`. The public site still serves the old demo checkout.

## Goal and verified state

Use **one Razorpay merchant** for registration fees and seat bookings. Run one ₹2 Test Mode purchase of each. ₹2 is the price of the test fixtures only. This release rejects Live Mode keys. The user has not approved real charges or a production cutover.

Both flows passed locally through the HTTP handlers and PostgreSQL 16 using a simulated gateway. Tests covered signature and amount checks, duplicate callbacks, webhook completion after closing the browser, and a late capture that preserves the next buyer’s seat and records a refund due. Backend race tests, vet, builds, and all 11 frontend tests passed. **No order or payment has been created against the merchant’s Razorpay sandbox.**

## Resume here

1. **Resolve credential access.** The user’s project instructions require the AWS Secrets Manager skill and runtime dynamic references through `asm-exec`. An official copy was fetched from `aws/agent-toolkit-for-aws` at revision `47fdb97647ceb24ee8fa4d98ad93f6fdd7e8b723`, under `plugins/aws-core/skills/aws-secrets-manager`. Preserve this rule in Claude. Never print secrets, fetch secret values directly, copy the tracked Biswajit `Backend/.env` into this branch, or stage credential files.
2. **Approval is pending** to copy only the existing Test Mode key pair into a new secret named `stagex/test/razorpay` in account `111708095958`, Mumbai (`ap-south-1`). Alternatively use an existing secret reference the user identifies. The default CLI profile reached this account. No StageX, Zaubx, or Razorpay match appeared in secret names, descriptions, or tags across its 17 enabled regions. No credential copy was made. The user deferred AWS profile cleanup.
3. **Verify the merchant** with a read-only authenticated request first. Confirm Test Mode, configure the participant API as described in the README, and use a distinct webhook secret. The local fixture database was running in Docker as `stagex-merchant-acceptance-db` on `127.0.0.1:32770` at handoff. Check `docker port stagex-merchant-acceptance-db 5432` before reuse. The isolated database has a ₹2 category and seat A1 for *Nritya Mahotsav*. The container uses `--rm`; stopping it removes its ephemeral data.
4. **Run both real sandbox checkouts** via StageX. Verify the order ID, payment ID, INR 200 paise, captured status, and the corresponding paid registration or confirmed booking. Configure Test Mode `payment.captured` delivery to a reachable HTTPS `/api/payments/webhook` for the integrated API. The public demo currently runs older code, and SSH to its Lightsail instance timed out. Coordinate a test endpoint before changing public routing. Record test results without credentials.
5. After merchant verification and client sign-off, agree on live pricing, refunds and deployment before merging into `main`. A live release also needs an explicit change to the test-only guards and checkout wording.

See [runtime settings and test commands](README.md#razorpay-test-mode-for-registration-and-seat-booking) and the [two-flow HTTP integration test](Backend/cmd/server/checkout_integration_test.go).
