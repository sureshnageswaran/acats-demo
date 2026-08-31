# ACATS Demo — Durable Execution + Bitemporal Data for Regulated Workflows

## Watch the Video
https://www.youtube.com/watch?v=Tp5j9ST04TM

A working demonstration of how Agentic AI can be strategically deployed as part of a Control Plane, with Durable Execution using **[Temporal](https://temporal.io)** in the Execution Plan and **[XTDB 2.0](https://xtdb.com)** (bitemporal data) in the Data Plane. The three-plane solution combines to address the failure modes of regulated back-office workflows: high rejection rates, multi-day processing times, and audit gaps that surface during regulatory examination.

Built for the Replay conference talk titled *When Money Moves* talk (Replay 2026). The workflow modeled is **ACATS** — the Automated Customer Account Transfer Service, the inter-broker protocol for moving a customer's account from one brokerage to another. ACATS is a good fit because every step is regulated (FINRA 11870, AML/KYC, SEC/CFTC auditability), failures are common, and the saga pattern maps naturally onto
its compensations.

> **Disclaimer.** This is demonstration software. All firms, clients,
> accounts, tax IDs, and holdings in the seed data are fictional. It is not
> production-ready ACATS software and is not affiliated with NSCC, FINRA, or
> any brokerage.

---

## The two demo arcs

The demo drives two pre-seeded transfers:

### Arc 1 — Transfer 8847: bitemporal replay (happy path)

A trust-account transfer runs cleanly: **Validate → Screen → Settle → Amend**.
After settlement, an amendment writes a backdated correction (an adjusted cost
basis) with its *valid time* set to the original settlement instant but its
*system time* set to now. Querying the same fact two ways then yields two
equally-true answers:

- `FOR VALID_TIME AS OF settlement` → the **corrected** value
- `FOR SYSTEM_TIME AS OF settlement` → the value **as originally recorded**

That is the regulatory-examination story: *"What did you know on April 27?"*
versus *"What is true now?"* — both answerable, both auditable.

### Arc 2 — Transfer 8848: saga unwind (failure path)

An individual rollover fails validation. The receiving firm has the client on
record as `David Peterson` (phonetic spelling captured at onboarding); the
delivering firm's records say `David Pedersohn` (legal spelling). FINRA 11870
requires an exact name match, so validation rejects the transfer and the
**saga compensations fire in reverse** (`VoidTIF` → `WriteTransferState(VOIDED)`).
The mismatch is **data-driven** — it lives in XTDB seed data, not in a feature
flag. An advisory AI agent triages the rejection and records a recommendation,
without being on the critical path.

See **[ARCHITECTURE.md](ARCHITECTURE.md)** for the full design.

---

## Components

| Service        | Command                | Default port | Role |
|----------------|------------------------|--------------|------|
| Front Desk     | `go run ./cmd/frontdesk`    | `:8090` | Back-office workstation. Two-transfer inbox; submitting fires the Temporal workflow (fire-and-forget). |
| Control Plane  | `go run ./cmd/controlplane` | `:8091` | Read-only operator view. Renders the bitemporal diff (8847) and the saga-unwind / identity diff (8848) from XTDB. |
| Worker         | `go run ./cmd/worker`       | —       | Connects to Temporal, registers the workflow + activities, holds the XTDB client. |
| LLM stub       | `go run ./cmd/llmstub`      | `:8092` | Stands in for a model endpoint; serves the advisory triage agent's responses deterministically. |
| Starter (CLI)  | `go run ./cmd/starter [transferID]` | — | Command-line alternative to the Front Desk; blocks on the workflow result. |
| XTDB 2.0       | (external, Podman/Docker)   | `:5432` pgwire, `:8080` healthz | Bitemporal store of record. |
| Temporal       | (Cloud or local dev server) | `:7233` | Durable execution engine. |

Convenience wrappers `runFrontDesk.sh`, `runControlPlane.sh`, `runWorker.sh`,
and `runLLMStub.sh` each `cd` to the repo root, source `.env` if present, and
launch the corresponding service.

---

## Prerequisites

- **Go 1.26+** (see `go.mod`)
- **XTDB 2.0** running and reachable over the Postgres wire protocol — e.g. via
  [Podman](https://podman.io) or Docker. Healthz on `:8080`, pgwire on `:5432`.
- **Temporal** — either a [Temporal Cloud](https://temporal.io/cloud) namespace
  with a namespace-scoped API key, or a local
  [Temporal dev server](https://docs.temporal.io/cli#dev-server) (`temporal server start-dev`).
- **`psql`** (PostgreSQL client) — for seeding XTDB.
- **Python 3 + reportlab** *(optional)* — only to regenerate the sample TIF PDFs
  (`pip install reportlab`).

---

## Quick start

```bash
# 1. Configure environment
cp .env.example .env
$EDITOR .env          # set TEMPORAL_ADDRESS, TEMPORAL_NAMESPACE, XTDB_DSN, ...

# 2. Provide a Temporal credential
#    Temporal Cloud: save your namespace-scoped API key to the path named by
#    TEMPORAL_API_KEY_FILE (default: temporalapi.key — gitignored).
#    Local dev server: no key needed; point TEMPORAL_ADDRESS at localhost:7233.

# 3. Start XTDB 2.0 (example with Podman; adjust image/version as needed)
podman run -d --name xtdb -p 5432:5432 -p 8080:8080 ghcr.io/xtdb/xtdb
./xtdb/isready.sh           # waits for healthz on :8080

# 4. Seed the database
./xtdb/preseed.sh           # loads xtdb/seed.sql
./xtdb/checkseed.sh         # prints row counts per table

# 5. (Optional) regenerate the sample TIF PDFs the Front Desk links to
python3 scripts/generate_tifs.py

# 6. Run the services (each in its own terminal)
./runWorker.sh
./runLLMStub.sh
./runFrontDesk.sh
./runControlPlane.sh
```

Then open the Front Desk at <http://localhost:8090>, submit a transfer, and
switch to the Control Plane at <http://localhost:8091> to watch it play out.
Or drive it from the CLI:

```bash
go run ./cmd/starter ACATS-TRF-8847   # happy path
go run ./cmd/starter ACATS-TRF-8848   # saga unwind
```

---

## Configuration

All runtime configuration is via environment variables (see
[`.env.example`](.env.example) for the full list and defaults):

| Variable | Purpose |
|----------|---------|
| `TEMPORAL_ADDRESS`      | Temporal frontend address (Cloud region host or `localhost:7233`). |
| `TEMPORAL_NAMESPACE`    | Temporal namespace. |
| `TEMPORAL_API_KEY_FILE` | Path to a file holding a Temporal Cloud API key. Gitignored. |
| `XTDB_DSN`              | Postgres-wire DSN for XTDB (must use `simple_protocol` — see ARCHITECTURE.md). |
| `XTDB_HOST/PORT/DB/USER`| Connection details used by `xtdb/preseed.sh`. |
| `LLMSTUB_URL`           | Base URL the worker uses to reach the LLM stub. |
| `LLMSTUB_ADDR`          | Listen address for the LLM stub. |
| `FRONTDESK_ADDR`        | Front Desk HTTP listen address. |
| `CONTROLPLANE_ADDR`     | Control Plane HTTP listen address. |

The defaults baked into the code point at the original demo's Temporal Cloud
namespace; set your own values in `.env` before running.

---

## Repository layout

```
activities/      Temporal activity implementations (validate, screen, settle,
                 amend, void, triage, classify, XTDB writes)
workflows/       ACATSTransferWorkflow — the saga
models/          Shared types (TransferInput, TransferResult, states)
cmd/
  frontdesk/     Back-office UI (embedded templates + static assets)
  controlplane/  Operator view (embedded templates + static assets)
  worker/        Temporal worker
  starter/       CLI workflow starter
  llmstub/       Deterministic stand-in for a model endpoint
  smoke/         Manual smoke-test harnesses per activity
  xtdbsmoke/     End-to-end XTDB client smoke test
xtdb/            XTDB client wrapper, seed.sql, and helper shell scripts
scripts/         generate_tifs.py — builds the sample TIF PDFs
docs/            Design notes
```

---

## Testing

The `cmd/smoke/*` programs are manual harnesses that exercise individual
activities (several self-stage an in-process LLM stub and/or expect a separate
XTDB instance via `XTDB_DSN`). The end-to-end XTDB client check is:

```bash
go run ./cmd/xtdbsmoke
```

---

## Security

- The Temporal Cloud API key is never committed: `*.key` and `.env` are
  gitignored. If you fork or clone, supply your own credential.
- Treat any committed seed data as fictional sample data only.

---

## License

[Apache License 2.0](LICENSE). See [NOTICE](NOTICE) for attribution.
