# StageX — PM & client conversation brief

19 November 2026 · Based on source inspection at commit c482e49. No deployment or load testing performed.

## 1. What it does and where it stands

**StageX brings event registration, audience ticket booking and organizer operations into one application.**

- Families: discover events, register performers, book audience seats and access certificates.
- Event staff: manage events, participants, seat maps and operational reports.
- Intended value: fewer disconnected forms, spreadsheets and manual reconciliations. This is a business hypothesis to validate with the client.

![StageX architecture](StageX-PM-architecture.svg)

The current deployment design packages these five components as containers that can run on one Linux server. Five containers do not mean five servers.

**Status: implementation base exists; readiness for live transactions is not established.** Payment flows are mocked and OTP generation has no SMS delivery in the inspected path. Changing hosting does not complete these integrations.

Client explanation: “The core platform is implemented. Before launch, we need to finish real payments and messaging, configure secure hosting, and verify the main workflows.”

## 2. Deployment choices and indicative cost

Only three planning scales: small (up to 1,000 monthly active users), medium (over 1,000–10,000), large (over 10,000–100,000). Assume normal activity with occasional booking spikes. These are planning bands, not tested capacity limits.

| Option | Small / month | Medium / month | Large / month | Main trade-off |
|---|---:|---:|---:|---|
| Linux server: Lightsail + current containers | $29–39 | $54–109 | $104–214 | Lowest change; team operates server and database |
| Managed containers + managed PostgreSQL | $101–146 | $126–262 | $237–524 | Less server maintenance; higher standing cost |
| Lambda APIs + PostgreSQL | $71–110 | $99–183 | $199–394 | Low API cost; adaptation and DB/network costs remain |

**Planning estimates in USD, not quotations.** Lightsail uses published bundle prices plus allowances. Managed/serverless calculations use US East reference rates and explicit allowances; Mumbai requires a regional quote. Costs include modeled compute, data storage, basic backups/logs and networking; assume modest media use and no redundant database. Exclude tax, SMS, payment fees, domains, development, heavy downloads and separate staging. Underlying assumptions are in the full report.

**Starting recommendation:** validate the existing implementation on an adequately sized server; choose managed containers when reducing operations is worth the higher baseline. Test a booking spike before committing to capacity.

**From-scratch alternative:** Lambda + DynamoDB + static hosting could model at about $6–16 / $15–35 / $72–142 across these scales, under the report's assumptions. It requires rebuilding data access, reports and booking logic. This is a different implementation, not an immediately available deployment option. Lower hosting bills must outweigh development and migration cost. Also assess an existing event platform if its features fit.

**Free usage:** AWS signup credits are temporary, not a permanent monthly hosting budget. Some services have recurring allowances; they do not make the complete application free. Compare costs after credits expire.

## 3. Before launch: fixes and decisions

**Must resolve for real transactions**

1. Payments: connect a real provider and verify settlement on the server; do not trust the browser's success flag.
2. Messaging and accounts: implement SMS delivery for OTP flows, provision real admin accounts and remove demo access.
3. Production setup: replace development secrets and localhost addresses; configure HTTPS, access restrictions and abuse controls.
4. Recovery and validation: back up database/media, test a restore, and verify payments, permissions and competing seat bookings.

**Depends on hosting:** managed/serverless hosting requires shared durable media storage, controlled migrations and an explicit approach to background cleanup and database connections.

**Client decisions needed:** which workflows are essential at launch; expected monthly users and busiest booking window; recurring budget and existing hosting capacity; acceptable downtime and data recovery needs.

**Suggested next step:** agree launch scope, finish the identified gaps, obtain a regional quote for one preferred option, then test normal usage and a brief spike before confirming a launch date.

Client explanation: “We recommend preserving the current investment unless a rebuild has a clear business benefit. The lowest hosting price alone is not the lowest total project cost.”

Evidence and detailed calculations: [full technical report](StageX-architecture-deployment-report.md), especially sections 6, 7, 9 and 10. Sources: repository Compose, API startup, authentication and payment code, plus linked official AWS pricing/documentation in that report.
