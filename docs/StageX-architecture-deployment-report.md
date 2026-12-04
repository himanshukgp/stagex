# StageX: architecture, deployment and cost decisions

**Technical learning and decision report · 19 November 2026**  
Repository inspected: `shubha28mca/stagex`, commit `c482e49`.  
Scope: source inspection and public service documentation. No application execution, infrastructure access, dependency installation, migration, or deployment was performed.

## Reading guide

This report explains the application, the infrastructure choices, and their economics. It includes alternatives for a new implementation without assuming a rewrite is worthwhile. The penultimate section recommends deployment options; the final section identifies work required before deployment.

**Evidence labels:** **Verified** means observed in source or linked provider documentation. **Assumption** means an explicit input to a scenario. **Judgment** means an architectural recommendation. Cost estimates are illustrative planning models, not measured capacity or provider quotations.

1. [Conclusions and corrections](#1-conclusions-and-corrections)
2. [What StageX does](#2-what-stagex-does)
3. [How the present implementation runs](#3-how-the-present-implementation-runs)
4. [Infrastructure concepts and responsibilities](#4-infrastructure-concepts-and-responsibilities)
5. [Three usage scales](#5-three-usage-scales)
6. [Cost models and free usage](#6-cost-models-and-free-usage)
7. [If implementing from scratch](#7-if-implementing-from-scratch)
8. [Other options and unresolved inputs](#8-other-options-and-unresolved-inputs)
9. [The best deployment options now](#9-the-best-deployment-options-now)
10. [Implementation issues and deployment gates](#10-implementation-issues-and-deployment-gates)

## 1. Conclusions and corrections

**Judgment:** Preserve Go, React and PostgreSQL unless a business requirement justifies replacing them. The immediate problems are unfinished integrations and production configuration. Changing hosting will not solve those problems.

For a modest first release, an existing suitable VPS or AWS Lightsail is the lowest-change candidate. Managed containers plus managed PostgreSQL reduce server maintenance at a higher baseline bill. Lambda deserves consideration for intermittent usage, but moving the existing application to it requires changes to startup, storage, background work and database connections.

A fresh Lambda/DynamoDB design could substantially reduce idle infrastructure charges. It would require rebuilding relational queries, administrative reports and booking transaction logic. Its savings must be compared with development and migration cost.

Corrections to earlier discussion:

- Monthly active users do not determine CPU/RAM. Earlier machine sizes were hypotheses, not benchmark results. A single modest machine might serve more users than the labels suggest, or fail under a concentrated booking spike.
- The earlier EC2 dollar ranges were unverified budgeting allowances. This report replaces them with explicit calculations and clearly labeled allowances.
- RDS is managed PostgreSQL, not automatically serverless or highly available. Multi-AZ and capacity choices cost separately.
- Fargate removes host administration but charges while tasks run. “Serverless” does not universally mean zero idle cost.
- Frontend containers can be replaced by static hosting without rewriting React. Combining APIs might simplify releases, but does not guarantee savings on an already shared machine.
- App Runner is closed to new customers from April 30, 2026. Existing-customer eligibility must be checked. AWS points to ECS Express Mode as an alternative. [AWS availability notice](https://docs.aws.amazon.com/apprunner/latest/dg/apprunner-availability-change.html).

## 2. What StageX does

**Verified:** StageX supports cultural-event participation and audience ticketing. Families discover events, manage participants, register performers, make payment attempts, book seats and view certificates. Administrators manage events, categories, venues, seat maps, participants, expenses and reports.

There are two distinct transactions: **registering a performer** and **buying an audience seat**. Their lifecycle and capacity rules should not be conflated.

**Business inference:** The product could replace disconnected forms, spreadsheets, manual payment tracking and seat allocation. The repository demonstrates features, not evidence of customer demand or a proven need for every feature.

| Component | Purpose | Source |
|---|---|---|
| Participant React app | Family-facing discovery and participation | [Frontend/App](../Frontend/src/App.jsx) |
| Participant Go API | Auth, registration, bookings and participant data | [Backend main](../Backend/cmd/server/main.go) |
| Admin React app | Operational and event administration | [AdminFrontend/App](../AdminFrontend/src/App.jsx) |
| Admin Go API | Role-controlled administrative operations and media | [AdminBackend main](../AdminBackend/cmd/server/main.go) |
| PostgreSQL | Shared transactional data | [Compose](../docker-compose.yml) |

The architecture has separate application processes sharing one database. It is not a collection of independently owned microservice databases. That is a reasonable arrangement for this domain and scale.

## 3. How the present implementation runs

### 3.1 Configured topology

```text
Browser: React executes here
  |-- HTML/JS/CSS --> host:5173 --> web:80 (Nginx)
  |-- API HTTP ----> host:8080 --> api:8080 -----------+
  |                                                  |
  |-- HTML/JS/CSS --> host:5174 --> admin-web:80        +--> db:5432
  |-- admin HTTP --> host:8081 --> admin-api:8081 -----+    PostgreSQL
                                       |                     |
                                  media volume          data volume
```

**Verified:** [Compose](../docker-compose.yml) defines five services, an implicit default network, a PostgreSQL data volume and an uploaded-media volume. It publishes database and API ports as well as website ports. PostgreSQL uses `postgres:16-alpine`; that floating tag does not establish the actual running patch version. The VPS and database versions supplied in conversation have not been independently verified.

Compose describes the stack; Docker Engine creates and runs its containers. A container is an isolated process environment sharing the Linux kernel, with image files, a writable layer and optional mounted storage. An image is its packaged filesystem and execution configuration. `EXPOSE` documents a port; Compose `ports` publishes it on the host.

The two Go Dockerfiles compile binaries in a build stage and copy them into non-root Alpine runtime images. The two React Dockerfiles build static bundles using Node, then copy them into Nginx images. Node is not the frontend runtime server in these final images. [Backend Dockerfile](../Backend/Dockerfile), [frontend Dockerfile](../Frontend/Dockerfile).

### 3.2 Request and configuration flow

The browser downloads React from Nginx, then makes API requests itself. The fetch wrapper constructs the URL and attaches a bearer JWT from local storage. The Go API executes handlers and SQL through pgx pools. [Browser client](../Frontend/src/api/client.js), [event repository](../Backend/internal/events/repository.go).

Inside the Compose network, `db` resolves to the PostgreSQL container. The browser does not use that network's service-name DNS. `localhost` means the caller's own environment: a remote visitor's laptop, an individual container, or the host, depending on who makes the connection.

Frontend API addresses are embedded at build time through Vite arguments. Go reads its configuration at startup. Consequently, changing frontend container environment variables after building does not replace embedded API URLs. [Frontend configuration](../Frontend/src/config/index.js), [backend configuration](../Backend/internal/config/config.go).

The current Nginx configurations provide SPA fallback, not API reverse proxying or HTTPS. A public deployment needs domain/DNS routing and TLS termination. A same-origin reverse proxy can route `/api` and `/admin` to the appropriate services; separate API domains are also valid but need matching CORS configuration. CORS is a browser rule, not authentication or a firewall. [Nginx](../Frontend/nginx.conf), [middleware](../Backend/internal/platform/middleware/middleware.go).

### 3.3 Startup, schema and durable data

```text
PostgreSQL healthy
  -> participant API connects and applies pending SQL migrations
  -> participant API healthy
  -> admin API applies its migrations and bootstraps accounts
```

The participant API owns some shared master-table migrations. Both APIs access the same database, with separate migration-history tables. SQL files are embedded in each binary; each migration file runs transactionally. The runners do not implement a global migration lock. [Participant runner](../Backend/internal/platform/database/database.go), [admin runner](../AdminBackend/internal/platform/database/database.go).

PostgreSQL data and admin uploads persist in named volumes. Volumes are not backups. Uploaded files, database backups and the encryption key used for sensitive participant fields all need a recoverable lifecycle. Losing the encryption key can make encrypted values unreadable even with a valid database backup. [Encryption implementation](../Backend/internal/platform/crypto/crypto.go).

## 4. Infrastructure concepts and responsibilities

### 4.1 VPS, EC2 and Lightsail

A VPS is a rented virtual machine. EC2 offers granular instance, storage and networking choices. Lightsail packages a VM, SSD, public IP on applicable plans and transfer allowance into a simpler monthly bundle. Both leave guest Linux and applications under your control.

Docker on a VM does not eliminate server maintenance. Tasks include OS security updates, Docker upgrades, disk monitoring, log rotation, startup after reboot, restart policies, certificates, backups and restoring service after failure. These can be automated, but the automation is still your responsibility.

### 4.2 Managed containers and Lambda

ECS Express Mode provisions a Fargate service, routing/load balancing, TLS and supporting configuration. You provide images and application settings. It can run several independent services, and custom task definitions can group an application with helper containers. Containers in one task deploy and scale together; unrelated APIs usually belong in separate services. It is not a direct Compose-file deployment. [Express Mode](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/express-service-overview.html), [custom task definitions](https://docs.aws.amazon.com/AmazonECS/latest/developerguide/express-service-advanced-customization.html).

Lambda's conventional event-function model executes handlers on demand. Existing Go HTTP code can be adapted rather than rewritten endpoint by endpoint, but the current images and startup lifecycle are not automatically Lambda-compatible. This report's Lambda calculations use conventional on-demand event functions, not other Lambda compute products.

| Responsibility | VM + Compose | Managed app containers / Lambda |
|---|---|---|
| Guest OS and container-host patching | Yours | Provider's |
| Application dependencies and image updates | Yours | Yours |
| Process recovery | Configure supervisor/restart behavior | Platform lifecycle, with your health/retry settings |
| TLS ingress and scaling machinery | Configure or purchase | Platform provides mechanisms; you configure policies |
| Authorization, payment correctness, secrets | Yours | Yours |
| Application logs, useful alarms, incident diagnosis | Yours | Yours, using managed integrations |
| Database backups | Yours if self-hosted | Separate database-service decision |

### 4.3 PostgreSQL on RDS

RDS hosts PostgreSQL and manages host operations, database maintenance mechanisms and automated backups. The API connects to an RDS endpoint instead of `db:5432`. It still uses SQL and PostgreSQL transactions.

You choose backup retention, maintenance windows, capacity and availability settings, and retain responsibility for schema changes, query tuning, access and restore verification. Multi-AZ is a separate availability choice. RDS reduces operational work; it does not guarantee cheaper bills or faster queries. [RDS responsibilities](https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/Welcome.html).

For a small instance, the minimum database bill can exceed the API execution bill. RDS and serverless application hosting are independent choices. DynamoDB would change the data model, not merely the connection hostname.

## 5. Three usage scales

These are **illustrative workload assumptions**, not forecasts. Each user makes four visits per month and approximately 25 API requests per visit: **100 API requests per monthly active user**. Static asset downloads are additional. Typical traffic is distributed, with short registration or booking spikes.

| Scale | Monthly active users | Reference point | API requests/month | Short peak to test |
|---|---:|---:|---:|---:|
| Small | Up to 1,000 | 1,000 | 100,000 | 5–10 requests/sec |
| Medium | Over 1,000–10,000 | 10,000 | 1 million | 25–50 requests/sec |
| Large | Over 10,000–100,000 | 100,000 | 10 million | 100–200 requests/sec |

Peak targets are independent test assumptions, not values deduced from monthly users. At 200 ms mean response time, 50 requests/sec corresponds to about ten in-flight requests on average; that is not the same as ten logged-in users. Slow database operations change the result.

Initial VM candidates: 2 vCPU/4 GB for small; 2–4 vCPU/8–16 GB for medium; 4–8 vCPU/16–32 GB for large. These are candidates for measurement, not mandatory upgrades at a user threshold. Burstable CPU plans need sustained-load checks.

Validate one representative browse/register/book mix and a brief spike. Measure response latency, error rate, CPU, RAM, database connections and lock waits. Include simultaneous attempts to buy the same seat. This establishes more than a request-count-only benchmark. No tests were executed in this investigation.

## 6. Cost models and free usage

### 6.1 Estimation rules

All amounts are **USD/month**, before tax, with 730 hours for continuously running resources. No introductory credits or commitments are deducted. Regions matter: the worked compute examples below use published **US East reference rates**, not Mumbai quotations. Lightsail figures are published bundle prices. Indian deployment requires a Mumbai calculator estimate before purchase.

The ranges include named allowances for common hosting costs. They exclude SMS, payment-gateway charges, domain registration, engineering labor, unusually heavy media downloads and extra environments. Staging can add substantial cost if it duplicates production continuously. No rupee conversion is supplied because exchange rates and billing charges vary.

### 6.2 VM baseline: least change

| Scale | Illustrative Lightsail bundle | Published bundle price | Backup/monitoring allowance | Working total |
|---|---|---:|---:|---:|
| Small | 2 vCPU, 4 GB, 80 GB SSD | $24 | $5–15 | **$29–39** |
| Medium | 2 vCPU/8 GB or 4 vCPU/16 GB | $44–84 | $10–25 | **$54–109** |
| Large | 4 vCPU/16 GB or 8 vCPU/32 GB | $84–164 | $20–50 | **$104–214** |

PostgreSQL is on the VM in this model. It is a single-server availability model. The allowance is a budget placeholder, not an AWS product quote; actual snapshot use and log retention determine charges. Regional transfer limits and CPU burst capacity apply. An existing paid VPS with enough spare capacity could have a lower incremental bill than buying any new instance. [AWS bundles](https://docs.aws.amazon.com/lightsail/latest/userguide/amazon-lightsail-bundles.html), [CPU baseline](https://docs.aws.amazon.com/lightsail/latest/userguide/baseline-cpu-performance.html).

### 6.3 Managed containers: ECS Express + PostgreSQL

Use static hosting for both React bundles and two separate API services. An initial reference allocation is 0.5 vCPU/1 GB for each API, with one task per service. Using reference Fargate Linux/x86 rates of roughly $0.04048/vCPU-hour and $0.004445/GB-hour:

```text
2 tasks × 730 hours × (0.5 × $0.04048 + 1 × $0.004445)
= approximately $36/month for API task compute alone
```

Task count and sizing must be configured explicitly; this is not a claim about Express Mode defaults. A shared ALB adds a baseline and usage charges. Database, public IPv4, logs and storage add further costs. Running two replicas per service roughly doubles task compute before other costs. [Fargate pricing](https://aws.amazon.com/fargate/pricing/), [load balancer pricing](https://aws.amazon.com/elasticloadbalancing/pricing/).

| Budget component | Small | Medium | Large |
|---|---:|---:|---:|
| API tasks: modeled allocation/scale allowance | $36 | $36–72 | $72–144 |
| Shared ALB and capacity allowance | $20–30 | $20–40 | $25–60 |
| Single-AZ PostgreSQL + storage allowance | $30–50 | $50–100 | $100–220 |
| IPv4, static/media storage, modest transfer, logs, backup allowance | $15–30 | $20–50 | $40–100 |
| **Working total** | **$101–146** | **$126–262** | **$237–524** |

Database allocations are **planning allowances**, not verified instance quotes or proof of sufficient capacity. A possible sizing progression is 2/4/8 GB database RAM, adjusted after testing. These totals assume an outbound networking design without NAT Gateway: publicly addressed Fargate tasks can have ingress restricted to the ALB and reach a private RDS instance. If private tasks use NAT or paid VPC endpoints, add those charges. Multi-AZ database protection is not included.

### 6.4 Serverless APIs: Lambda + HTTP API + PostgreSQL

Assume 512 MB memory and **200 ms billed duration per invocation**, including initialization in the average; no provisioned concurrency. Actual bcrypt, SQL and cold-start time must be measured. Use $0.20/million Lambda requests, $0.0000166667/GB-second and $1/million HTTP API requests as reference rates.

```text
GB-seconds = requests × 0.5 GB × 0.2 seconds
API execution cost = Lambda requests + Lambda duration + HTTP API requests
```

| API costs only | Small: 0.1M | Medium: 1M | Large: 10M |
|---|---:|---:|---:|
| Lambda before free allowance | $0.19 | $1.87 | $18.67 |
| HTTP API, no introductory waiver | $0.10 | $1.00 | $10.00 |
| **API subtotal before free allowance** | **$0.29** | **$2.87** | **$28.67** |
| **API subtotal with unused Lambda monthly allowance** | **$0.10** | **$1.00** | **$21.80** |

Sources: [Lambda pricing](https://aws.amazon.com/lambda/pricing/), [HTTP API pricing](https://aws.amazon.com/api-gateway/pricing/). The allowance is shared with other eligible usage; do not subtract it separately for each function.

Now include the rest of the application:

| Budget component | Small | Medium | Large |
|---|---:|---:|---:|
| API subtotal before free allowance | $0.29 | $2.87 | $28.67 |
| Single-AZ PostgreSQL + storage allowance | $30–50 | $50–100 | $100–220 |
| One NAT Gateway, IPv4 and modest processing allowance | $36–45 | $36–50 | $40–65 |
| Static hosting, media, logs, backup allowance | $5–15 | $10–30 | $30–80 |
| **Working total, rounded** | **$71–110** | **$99–183** | **$199–394** |

Why NAT here? Lambda attached to the VPC for a private database also needs outbound access to public SMS/payment APIs. A public subnet alone does not give a VPC Lambda function a public IP. One NAT Gateway is a simple cost-model assumption, not a high-availability recommendation. At a reference $0.045/hour, its hourly fee alone is $32.85/month; IPv4 and processing add charges. [Lambda internet access](https://docs.aws.amazon.com/lambda/latest/dg/configuration-vpc-internet.html), [VPC pricing](https://aws.amazon.com/vpc/pricing/).

Outbound work could be split into non-VPC functions, or a different database/network design selected. That trades extra application design for removal of NAT cost. RDS Proxy is **not included**: bounded function concurrency and small reused pools might suffice initially; a proxy adds cost if needed. Raising average duration to 1 second multiplies the duration component by five, not the whole bill.

These examples show why a nearly free API does not imply nearly free hosting. They are models of ordinary loads, not upper spending limits. Set budgets and concurrency/instance limits, and retain graceful overload behavior.

### 6.5 What is actually free on AWS?

There is no universal monthly cash grant covering the whole stack. Provider credits and recurring service allowances are different.

- **New-account credits:** AWS advertises $100 at signup, with opportunities to earn up to another $100. These are finite credits, not $200 every month. A free plan ends after six months or credit exhaustion, whichever comes first.
- **Expiry ambiguity:** current AWS FAQ text mentions six-month expiry for the newer signup experience while other sections and billing documentation mention twelve months for some credits. Account cohort and the displayed credit expiry must be checked; this report does not promise a universal twelve-month period.
- **Recurring Lambda allowance:** the pricing page lists 1 million requests and 400,000 GB-seconds monthly for eligible usage. It does not make the database or API Gateway permanently free.
- **Legacy service trials:** familiar 750-hour EC2/RDS and twelve-month API Gateway offers are subject to account eligibility and product limits. Do not assume they cover the machine sizes or RDS deployment proposed here.

Use post-credit costs to choose architecture. Treat signup credits as a temporary reduction, and check Billing for exact eligibility and expiry. Sources: [AWS Free Tier FAQ](https://aws.amazon.com/free/free-tier-faqs/), [AWS Billing FAQ](https://docs.aws.amazon.com/awsaccountbilling/latest/aboutv2/free-tier-FAQ.html), [Lambda pricing](https://aws.amazon.com/lambda/pricing/).

## 7. If implementing from scratch

A fresh design should first identify which workflows must exist. Removing unnecessary custom functionality can save much more engineering effort than reducing a small server bill. None of the alternatives below requires replacing Go merely to change hosting.

### 7.1 Simple modular application + PostgreSQL

Build one Go application with separate participant and administrator modules and explicit role/ownership checks. Retain separate UI routes or bundles where useful. Use one schema migration process, a single payment integration, and static frontend assets. Deploy on one small VM or one managed container service.

**Advantages:** fewer deployable parts, straightforward SQL reporting, reuse of existing domain knowledge, simple transactions. **Trade-offs:** shared release/scale boundary; VM maintenance unless using managed hosting. Authorization still matters even in a single process.

**Savings judgment:** strongest simplification candidate, but limited automatic hosting savings: the present four app containers already share one VM. Consolidating them does not turn a $24 server into a $1 server. It may reduce development and operational overhead more than infrastructure cost.

### 7.2 Static React + Lambda + DynamoDB + object storage

Build API handlers around explicit data access patterns. Store events, families, registrations and booking records in DynamoDB; store uploads in object storage. Use conditional writes/transactions for seat claims and idempotent payment updates. Route admin reports through designed indexes or maintained aggregates. A function outside a customer VPC can reach public providers without a NAT Gateway.

**Advantages:** removes the always-on PostgreSQL instance and potentially NAT cost; usage-based API/database charges can be very low when idle. **Trade-offs:** substantial data-model and reporting redesign, index/write amplification, vendor-specific access patterns, migration and testing effort. DynamoDB TTL deletion is asynchronous, so booking expiry must compare timestamps during claims; it cannot depend on TTL removing a record on time. [DynamoDB TTL](https://docs.aws.amazon.com/amazondynamodb/latest/developerguide/TTL.html).

Illustrative database model: each API request averages five billed read units and one billed write unit, already including transactional/index overhead; reference prices $0.125/million reads and $0.625/million writes. That yields **$0.125 / $1.25 / $12.50** in request charges at the three reference scales. Item size, consistency, index count, reports and retries can change this dramatically. [DynamoDB pricing](https://aws.amazon.com/dynamodb/pricing/).

| Fresh serverless design | Small | Medium | Large |
|---|---:|---:|---:|
| Lambda + HTTP API before allowances | $0.29 | $2.87 | $28.67 |
| Modeled DynamoDB request charges | $0.13 | $1.25 | $12.50 |
| DB storage/backup, static/media, logs and supporting services allowance | $5–15 | $10–30 | $30–100 |
| **Illustrative infrastructure total** | **$6–16** | **$15–35** | **$72–142** |

Assumes modest data volume and downloads, no managed-auth subscription, no paid analytics pipeline, and no NAT. SMS, payment fees, development and tax remain excluded. This is a conditional estimate for a **different implementation**, not a cheaper hosting button for the current repository.

### 7.3 Existing event/ticketing product plus a small custom site

If the essential need is registration, payment and standard ticketing, evaluate buying those workflows and building only the differentiating features. This can remove most backend development and operational work.

The fit is uncertain: performer age/category rules, family profiles, certificates, offline entries, custom seat design and finance reports may exceed standard products. Request a feature and export comparison before selecting a vendor. No vendor price is assumed here.

Compare subscription + per-ticket fees + payment fees + required custom work against the full custom application's cost. Avoid counting payment fees twice if bundled. A low or zero monthly subscription can still become expensive when ticket revenue grows.

### 7.4 Is a rewrite financially justified?

```text
Break-even months = incremental rewrite and migration cost
                    / monthly net operating savings
```

For illustration only: a $5,000 rewrite saving $50/month takes 100 months to recover through hosting savings alone. Improved product fit or development speed could justify it sooner, but those are separate benefits. Do not promise “tremendous savings” without distinguishing infrastructure percentage savings from total ownership savings.

**Judgment:** for the existing repository, fix launch blockers first. For a genuinely fresh project, shortlist the modular SQL design and the Lambda/DynamoDB design; buy existing workflows if they fit well enough. Reserved-seat correctness and verified payment settlement remain essential in every design.

## 8. Other options and unresolved inputs

**Cloud Run:** a serious non-AWS alternative for keeping the Go HTTP services while gaining request-based billing and scale-to-zero. The request-based free tier includes compute allowances; PostgreSQL, media and networking still cost separately. It can require less execution-model adaptation than Lambda. If AWS is not a constraint, compare it before choosing ECS; this report's AWS familiarity does not make AWS automatically optimal. Exact whole-stack cost is not estimated without a database and region choice. [Cloud Run pricing](https://cloud.google.com/run/pricing).

**Aurora Serverless:** compatible versions can pause at zero ACUs, but storage still costs money and resume latency matters. Open connections and RDS Proxy can prevent pausing. It is not safe to assume it is cheaper than a small PostgreSQL instance for regular activity. [AWS pause/resume behavior](https://docs.aws.amazon.com/AmazonRDS/latest/AuroraUserGuide/aurora-serverless-v2-auto-pause.html).

**Plesk:** a hosting control panel, not a compute architecture. Determine Linux versus Windows, privileges, support for long-running Go services or Docker, reverse-proxy control, database access, storage and backups. Static React hosting alone does not establish support for the APIs. If existing hosting already supports everything, incremental cost may be low. No Plesk server was inspected.

**Avoid premature complexity:** Kubernetes, multiple databases, replacing SQL with DynamoDB solely because Lambda is selected, and splitting every module into a service have no demonstrated need here.

Inputs still needed for a final purchase decision: actual monthly users and peak booking demand; media/download volume; region; current hosting bill and capacity; acceptable downtime/data loss; required release features; whether independent organizations need tenancy isolation; account eligibility for credits. Their absence is why this report uses scenarios instead of a false precise quote.

The next validation is limited: select one topology, obtain an itemized regional quote, exercise the principal workflows and a brief load spike in an authorized test environment, and verify one restore. No broad edge-case program is required to answer the initial hosting question.

## 9. The best deployment options now

### Option 1 — Existing VPS or Lightsail + Compose

**Default candidate for the first modest release.** Keep the two APIs and PostgreSQL; add production ingress/configuration and recovery arrangements. Use the current static frontend containers initially if that is simplest.

**Cost:** approximately $29–39/month small, $54–109 medium, $104–214 large in the Lightsail model. Existing hosting can be cheaper incrementally. **Benefit:** least migration effort. **Trade-off:** server/database operations and a shared failure boundary. Choose a measured size, not a user-count-driven upgrade.

### Option 2 — Static frontends + managed Go containers + managed PostgreSQL

**Preferred when reducing server maintenance is worth a higher baseline.** On AWS, evaluate ECS Express/Fargate and RDS. Keep participant/admin APIs separate initially. Move media to durable shared storage and migrations to a controlled release step.

**Cost:** approximately $101–146/month small, $126–262 medium, $237–524 large under the explicit single-replica/Single-AZ baseline and allowances in section 6. More redundancy costs extra. **Benefit:** reuse of current HTTP services with managed lifecycle. **Trade-off:** standing task, load balancer and database charges. Evaluate Cloud Run instead if provider choice is open and idle-cost reduction is a priority.

### Option 3 — Static frontends + Lambda/HTTP API + PostgreSQL

**Conditional option for intermittent traffic and deliberate adaptation.** Keep SQL initially; adapt HTTP invocation, media, migrations and background housekeeping. Limit concurrency against available database capacity.

**Cost:** approximately $71–110/month small, $99–183 medium, $199–394 large in the private-RDS plus one-NAT model. **Benefit:** very low API execution cost. **Trade-off:** meaningful adaptation with database/network costs remaining. A fresh DynamoDB implementation can reduce these costs further, but belongs to the rebuild decision in section 7.

**Recommendation:** choose Option 1 for minimum immediate change and low initial spend, or Option 2 for reduced infrastructure maintenance. Do not rewrite for Option 3 until its savings exceed the transition cost or its execution model offers another concrete benefit. At larger usage, first measure SQL and contention; adding application instances alone may not increase booking throughput.

## 10. Implementation issues and deployment gates

Findings below are source-backed unless explicitly marked as an inspection limitation. This is not a full security audit or proof of runtime failure. “Before launch” means before enabling the relevant real-user workflow.

### 10.1 Resolve before a public transactional launch

**1. Real payment settlement is absent.** The server wires `MockProvider`; registration confirmation accepts client-reported success, and ticket confirmation also receives a success flag. A protected endpoint is not proof that money arrived. Implement provider-authoritative verification, signed webhooks, idempotency and reconciliation before accepting money. Verify amount, currency and the local order/booking association. [Provider wiring](../Backend/cmd/server/main.go), [registration confirmation](../Backend/internal/payments/controller.go), [ticket confirmation](../Backend/internal/tickets/controller.go).

**2. SMS delivery is absent from OTP sending.** `SendOTP` generates/stores a hash but makes no SMS request. Non-production returns the code; production hides it without adding delivery. Wire a real provider or explicitly select another working authentication flow before enabling OTP registration/login. [OTP service](../Backend/internal/auth/service.go), [environment wiring](../Backend/cmd/server/main.go).

**3. Demo administrator bootstrap runs at startup.** Known demo accounts are created when missing, without an environment gate in the bootstrap call. Establish controlled production account provisioning and remove or rotate any previously seeded credentials. `APP_ENV=production` alone does not disable this. No credentials are reproduced here. [Bootstrap](../AdminBackend/internal/identity/identity.go), [admin startup](../AdminBackend/cmd/server/main.go).

**4. Production configuration is incomplete.** Compose uses development mode, embedded localhost API/media URLs and development secrets. Select strong independent signing/encryption keys; configure public HTTPS addresses and CORS; remove unnecessary public database/API exposure. The validation functions reject particular development defaults, not all weak secrets. [Compose](../docker-compose.yml), [backend config](../Backend/internal/config/config.go), [admin config](../AdminBackend/internal/config/config.go).

**5. Registration payment updates need stronger failure handling.** The success path ignores the error from `MarkPaymentStatus` and separately updates registration status. A failed payment-row update could leave inconsistent records. Make the state transition atomic/recoverable and test failure behavior as part of real integration. [Payment service](../Backend/internal/payments/service.go).

**6. Public authentication needs abuse controls.** The inspected OTP code limits attempts per challenge, but the inspected routes/middleware show no general request throttling. Set login/OTP issuance limits and SMS spend controls at the application or edge, and verify them. This is a source observation, not a claim about unseen infrastructure controls. [OTP service](../Backend/internal/auth/service.go), [middleware](../Backend/internal/platform/middleware/middleware.go).

**7. Establish recoverability and data handling.** Back up database and media off the application host and test restoration, including protected encryption-key recovery. Review whether collecting/storing Aadhaar is necessary and restrict its access; encryption code is not proof of appropriate collection or comprehensive protection. This is an engineering data-minimization recommendation, not a legal compliance conclusion. [Crypto](../Backend/internal/platform/crypto/crypto.go), [media persistence](../docker-compose.yml).

### 10.2 Resolve for the selected hosting model

| Finding | Required decision/action | Evidence |
|---|---|---|
| Migrations run on each API startup; no global lock | Serialize migrations before scaled rollouts; preserve participant-before-admin order | [Both runners](../Backend/internal/platform/database/database.go), [admin runner](../AdminBackend/internal/platform/database/database.go) |
| Local media files | Retain durable volume on VM; use shared/object storage for replaceable instances | [Media service](../AdminBackend/internal/eventadmin/media.go) |
| Background sweeper lives inside API | Use scheduled work where instances can suspend; expiry correctness already compares time, so do not assume sweeper suspension alone permits double selling | [Ticket service](../Backend/internal/tickets/service.go), [repository](../Backend/internal/tickets/repository.go) |
| pgx pool maximums are 10 and 8 per process | Budget aggregate connections across replicas; reduce pools/cap scaling or add pooling if measured need | [Participant pool](../Backend/internal/platform/database/database.go), [admin pool](../AdminBackend/internal/platform/database/database.go) |
| Compose has no restart policies; only db/api have health checks | Configure recovery and health for every deployed service | [Compose](../docker-compose.yml) |
| PostgreSQL host port is published | Avoid conflict with existing host PostgreSQL; prefer private DB connectivity | [Compose](../docker-compose.yml) |
| Floating images and runtime dependency versions | Produce repeatable release artifacts; check supported versions and vulnerabilities | [Backend Dockerfile](../Backend/Dockerfile), [frontend Dockerfile](../Frontend/Dockerfile) |

### 10.3 Improvements that need not block the first suitable release

Combining Go services, moving every frontend to a CDN, adopting DynamoDB, adding read replicas, and building multi-region recovery are not universal launch prerequisites. They should follow demonstrated cost, capacity or availability needs. Refund automation can wait if an explicit offline refund process is acceptable and accurately presented to users.

### 10.4 Minimum release verification

- Public domains serve HTTPS; both frontends call the intended APIs and load media correctly.
- Participant and admin sign-in work; unauthorized roles and cross-account data access are rejected.
- OTP delivery works without exposing codes; issuance limits behave as configured.
- A provider test payment, duplicate callback and failed payment produce consistent application states.
- Two competing buyers cannot both obtain the same seat; expired holds become available correctly.
- A fresh database migrates in the required order; a repeated startup does not reapply completed migrations.
- Restart/redeployment preserves data and media; one backup restore succeeds.
- Representative traffic and a brief spike meet agreed latency/error targets without exhausting DB connections.
- Logs, basic availability/error alerts and spend alerts are visible; demo credentials are absent.

**Assessment:** the repository is a useful implementation base with a coherent relational model and container packaging. It is not yet established as ready for real payments and public production use. Resolving the specific launch gaps is more urgent than changing its language or selecting a fashionable hosting model.
