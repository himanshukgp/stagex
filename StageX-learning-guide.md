# StageX: Architecture and Docker Learning Guide

Repository inspected: `shubha28mca/stagex`, commit `c482e49`  
Local checkout: `/Users/souvikpaul/PROJECT/stageX`  
Scope: read-only technical investigation. Nothing has been built, started, or deployed.

This guide records the initial inspection. It is not a complete deployment audit. Configuration describes intended behavior; runtime behavior has not been tested. Staging and Plesk infrastructure have not been inspected.

## Index

1. [Application purpose](#1-application-purpose)
2. [Components and architecture](#2-components-and-architecture)
3. [Startup and database ownership](#3-startup-and-database-ownership)
4. [Authentication and request flow](#4-authentication-and-request-flow)
5. [External integration status](#5-external-integration-status)
6. [Docker: images and containers](#6-docker-images-and-containers)
7. [Networking: caller location matters](#7-networking-caller-location-matters)
8. [Initial deployment concerns](#8-initial-deployment-concerns)
9. [Learning roadmap](#9-learning-roadmap)
10. [Conceptual checkpoint](#10-conceptual-checkpoint)

All source paths below are relative to the checkout. Links open the inspected local files.

## 1. Application purpose

StageX supports cultural events, including performer registration and audience seat booking. Families browse events, manage participants, register performers, book seats, and access certificates. Administrators manage events, master data, participants, seating, and reports.

Performer registration and audience ticket booking are separate workflows.

Evidence: [participant routes](Frontend/src/App.jsx), [participant API surface](Frontend/src/api/endpoints.js), [admin server wiring](AdminBackend/cmd/server/main.go).

## 2. Components and architecture

| Directory | Compose service | Responsibility | Host → container port |
|---|---|---|---|
| `Frontend/` | `web` | Participant React SPA, served by Nginx | `5173 → 80` |
| `Backend/` | `api` | Participant Go API | `8080 → 8080` |
| `AdminFrontend/` | `admin-web` | Operational Admin and Event Admin React console | `5174 → 80` |
| `AdminBackend/` | `admin-api` | Role-protected admin Go API; also serves media | `8081 → 8081` |
| PostgreSQL image | `db` | Shared database | `5432 → 5432` |

Evidence: [docker-compose.yml](docker-compose.yml).

```text
Browser — React executes here
  |
  +-- HTML/JS/CSS ------> host:5173 --> web:80 [Nginx]
  |
  +-- participant HTTP -> host:8080 --> api:8080 ------+
  |                                                   |
  +-- HTML/JS/CSS ------> host:5174 --> admin-web:80     +--> db:5432
  |                                                   |    PostgreSQL
  +-- admin HTTP ------> host:8081 --> admin-api:8081 --+        |
                                         |                    v
                                         v              stagex_pgdata
                                   stagex_media          named volume
                                   named volume

All five services join Compose's implicit default network.
Browser-to-API traffic uses published host ports in this configuration.
```

Both Go APIs access the same database directly. They are separate deployment units but are coupled through shared tables and migration ordering.

Both frontend Nginx configurations serve static assets and fall back to `index.html` for React routing. Neither config contains API proxy routing or TLS termination.

Evidence: [participant Nginx](Frontend/nginx.conf), [admin Nginx](AdminFrontend/nginx.conf).

## 3. Startup and database ownership

The configured backend startup sequence is:

```text
db healthy
    → api connects and applies participant migrations
    → api healthy
    → admin-api applies admin migrations and bootstraps admin accounts
```

The frontend dependencies require their APIs to start; they do not explicitly require API health.

Both APIs embed SQL migrations in their binaries and run pending migrations at startup. Each migration file executes in a transaction.

| API | Migration directory | History table |
|---|---|---|
| Participant | `Backend/internal/platform/database/migrations/` | `schema_migrations` |
| Admin | `AdminBackend/internal/platform/database/migrations/` | `admin_schema_migrations` |

Participant migrations also create shared master tables with `admin_` prefixes. Therefore, admin startup depends on participant migrations completing first. A table prefix does not identify which binary creates it.

Both configured database URLs target hostname `db`, port `5432`, database `stagex`, with `sslmode=disable`. Credentials are intentionally omitted.

Evidence: [Compose dependencies](docker-compose.yml), [participant migration runner](Backend/internal/platform/database/database.go), [admin migration runner](AdminBackend/internal/platform/database/database.go), [participant startup](Backend/cmd/server/main.go), [admin startup](AdminBackend/cmd/server/main.go).

## 4. Authentication and request flow

The participant browser client reads a JWT from local storage and attaches an `Authorization: Bearer …` header. The admin client uses separate storage keys and its own API base URL.

The admin backend applies distinct role guards to `/admin/ops/*` and `/admin/event/*`.

A representative event-list request follows this path:

```text
React calls eventsApi.list(filters)
  → request('/api/events', ...)
  → browser fetch(API_BASE_URL + path)
  → Go middleware and route
  → controller → service → repository
  → pgx connection pool → PostgreSQL
  → JSON response → React
```

The participant API configures one allowed browser origin through CORS middleware. CORS governs browser access to responses; it does not replace authentication or network access controls.

Evidence:

- [Participant API functions](Frontend/src/api/endpoints.js)
- [Participant fetch wrapper](Frontend/src/api/client.js)
- [Admin fetch wrapper](AdminFrontend/src/api/client.js)
- [Go route wiring](Backend/cmd/server/main.go)
- [Event repository SQL](Backend/internal/events/repository.go)
- [CORS middleware](Backend/internal/platform/middleware/middleware.go)
- [Admin role guards](AdminBackend/cmd/server/main.go)

## 5. External integration status

| Integration | Verified implementation | Implication |
|---|---|---|
| SMS / OTP | OTP generation and hash storage; `SendOTP` contains no SMS delivery call | Real SMS delivery is not implemented in this path |
| Development OTP | Code returned in API response whenever environment is not `production` | Staging also receives this behavior with the current environment check |
| Registration payments | Server explicitly wires `MockProvider` | Changing the environment alone does not enable real payments |
| Payment confirmation | Protected endpoint accepts a client-reported success value | This is not an authenticated payment-provider webhook |
| Ticket payments | Repository records provider as `mock` | Audience booking payments also need further integration work |

References to Razorpay and webhooks in comments describe intended integration points; they do not establish working external integration.

Evidence: [OTP service](Backend/internal/auth/service.go), [environment wiring](Backend/cmd/server/main.go), [payment controller](Backend/internal/payments/controller.go), [payment routes](Backend/internal/payments/routes.go), [ticket repository](Backend/internal/tickets/repository.go).

## 6. Docker: images and containers

An **image** packages filesystem layers and execution metadata. A **container** is an instance of that image with isolated processes, a writable filesystem layer, and runtime configuration.

Linux containers share the host kernel. A VM supplies its own kernel. Namespaces provide isolated views of resources; cgroups provide resource accounting and controls. Containerization does not automatically assign explicit CPU or memory limits.

StageX's participant API uses a multi-stage build:

```dockerfile
RUN CGO_ENABLED=0 GOOS=linux go build -o /out/stagex-api ./cmd/server

FROM alpine:3.20
RUN apk add --no-cache ca-certificates && adduser -D -u 10001 appuser
COPY --from=build /out/stagex-api /usr/local/bin/stagex-api
USER appuser
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/stagex-api"]
```

The build stage compiles Go. The final image contains Alpine, certificates, and the executable. Starting the container executes that binary without compiling again. Compared with a typical Spring Boot container, it packages a native executable rather than a JAR plus JVM.

`EXPOSE 8080` is metadata; host publishing is configured separately:

```yaml
ports:
  - "8080:8080"
```

The mapping is `HOST_PORT:CONTAINER_PORT`.

Common mistakes: assuming the compiler exists in the final image; treating an image as a running process; assuming `EXPOSE` publishes a port.

Evidence: [Backend/Dockerfile](Backend/Dockerfile), [Compose](docker-compose.yml). Concept reference: [Docker overview](https://docs.docker.com/get-started/docker-overview/).

## 7. Networking: caller location matters

| Caller | Destination in the configured local setup | Reason |
|---|---|---|
| Browser on Docker host | `http://localhost:8080` | Uses the host's published API port |
| API container | `db:5432` | Compose DNS resolves the database service |
| API health check inside API container | `http://localhost:8080/api/health` | Checks its own container |
| Remote user's browser | Publicly reachable API address required | Its `localhost` points to the user's computer |

`localhost` means loopback in the caller's network namespace. Inside `api`, it refers to that container, not PostgreSQL or the Docker host.

Compose creates a default network because no explicit networks are declared. Services discover each other by service name. Container IPs may change; callers should use stable service names. API-to-database communication does not need PostgreSQL's published host port.

The critical frontend configuration is:

```yaml
args:
  VITE_API_BASE_URL: http://localhost:8080
```

Vite embeds this value in the built JavaScript. The browser then uses it in `fetch`. Restarting Nginx with a different runtime environment variable does not rewrite the existing bundle.

This distinguishes two configuration models:

- **Go APIs:** read environment variables at process startup.
- **React bundles:** these API URLs are resolved at build time.

Common mistakes: using `db` or `api` as public browser hostnames; using container `localhost` for a different service; changing frontend runtime variables and expecting the compiled JavaScript to change.

Evidence: [frontend build arguments](docker-compose.yml), [frontend Dockerfile](Frontend/Dockerfile), [frontend URL configuration](Frontend/src/config/index.js), [browser fetch](Frontend/src/api/client.js). Concept reference: [Compose networking](https://docs.docker.com/compose/how-tos/networking/).

## 8. Initial deployment concerns

These are findings from configuration, not a complete readiness assessment.

| Finding | Why it matters |
|---|---|
| Browser API URLs use `localhost` | A remote browser would target its own machine |
| Compose sets `APP_ENV: development` | Production safeguards and OTP behavior depend on environment |
| Development credentials and bootstrap accounts exist | Credential provisioning and bootstrap behavior need review; values are omitted here |
| Database port `5432` is published | Can conflict with host PostgreSQL and creates an additional exposure path |
| All published ports omit a bind address | Docker normally publishes on all host interfaces; actual reachability depends on network controls |
| No TLS or ingress reverse proxy is configured here | Public HTTPS and routing need an infrastructure design |
| Payments and SMS are incomplete | Starting containers would not establish functioning real-world integrations |
| No restart policies appear in Compose | Automatic recovery behavior must be deliberately chosen |
| Only `db` and `api` have Compose health checks | Admin API and frontend health are not monitored by Compose checks |
| Database and media use named volumes | Backup, restore, permissions, and retention need planning |

Open infrastructure questions: whether staging PostgreSQL runs on the host or in a container; which ports are occupied; available DNS and TLS management; Plesk OS, privileges, Docker availability, Go process support, and PostgreSQL access.

No changes are proposed for execution during this learning exercise.

## 9. Learning roadmap

| Session | Focus | Status |
|---|---|---|
| 1 | Architecture; images versus containers; caller network perspective | Initial notes in this guide |
| 2 | Trace participant and admin requests; HTTP/TCP, authentication, CORS | Detailed walkthrough pending |
| 3 | Build contexts, layers, cache, registries; build/run internals; namespaces and cgroups | Pending |
| 4 | Compose line by line; volumes, initialization, migrations, startup, logs, health and restart behavior | Pending |
| 5 | Public traffic: DNS, reverse proxy, TLS, firewall; host versus container PostgreSQL | Pending |
| 6 | VPS versus Plesk; readiness, blockers, deployment verification and questions for Biswajit | Pending |

Each session will use repository snippets, distinguish verified behavior from recommendations, and finish with a conceptual question before evaluating understanding.

## 10. Conceptual checkpoint

Suppose this exact configuration runs on a VPS and you open the participant website from your laptop:

1. Where does the browser send API requests?
2. Would changing the frontend API URL to `http://api:8080` solve the problem?
3. Which caller could resolve `api` through Compose DNS?

Explain the answers from the caller's network perspective. Evaluation is intentionally left for the interactive session.
