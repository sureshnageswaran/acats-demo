# Architecture

This document explains how the ACATS demo is put together and why the key
design decisions were made. For setup and running instructions, see
[README.md](README.md).

---

## Thesis

Compliance constraints in regulated financial workflows aren't background
context — they are design requirements. This demo is the proof point. It shows
three technologies composing to address the characteristic failure modes of
regulated back-office processing:

- **Temporal** (durable execution) — workflows survive process restarts; the
  saga pattern makes compensations first-class rather than ad-hoc cleanup.
- **XTDB 2.0** (bitemporal data) — every fact carries both a *valid time* (when
  it was true in the world) and a *system time* (when the database learned it).
  This makes "what did we know, and when?" a query, not a forensic exercise.
- **An advisory AI agent** — surfaces a recommendation on rejection, explicitly
  *off* the deterministic critical path.

ACATS — moving a customer account between brokerages — was chosen because every
step is regulated (FINRA 11870 name matching, AML/KYC screening, SEC/CFTC
auditability), rejections are common, and a transfer is a natural saga.

---

## Service topology

Services are deliberately kept as **separate processes with separate ports** —
no monorepo workspace, no shared in-process state. Clean separation of concerns
is a stated design principle, and it mirrors how these responsibilities are
split in a real back office.

```
            ┌───────────────┐         ┌──────────────────┐
  browser ─▶│  Front Desk    │  starts │  Temporal        │
   :8090    │  (cmd/frontdesk)│────────▶│  (Cloud / dev)   │
            └───────────────┘ workflow └────────┬─────────┘
                                                │ polls task queue
                                                ▼
            ┌───────────────┐         ┌──────────────────┐
  browser ─▶│ Control Plane  │  reads  │  Worker          │
   :8091    │(cmd/controlplane)│◀──────┐│  (cmd/worker)    │
            └───────────────┘         ││  + activities    │
                    │                 │└────────┬─────────┘
                    │ reads           │         │ reads/writes
                    ▼                 │         ▼
            ┌─────────────────────────┴──────────────────┐
            │  XTDB 2.0  (Postgres wire :5432, healthz :8080) │
            └────────────────────────────────────────────┘
                                      ▲ POST /v1/triage
            ┌───────────────┐         │
            │  LLM stub      │◀────────┘ (worker, on rejection)
            │  (cmd/llmstub) │  :8092
            └───────────────┘
```

- **Front Desk** (`:8090`) — the operations workstation. A static inbox of two
  TIFs (Transfer Initiation Forms). Submitting one calls
  `client.ExecuteWorkflow` and returns immediately; it does **not** block on the
  result. The Front Desk does not create transfer records — those already exist
  in XTDB as `PENDING` from the seed. Submit is a theatrical trigger, not a data
  write.
- **Worker** — connects to Temporal, registers `ACATSTransferWorkflow` and all
  activities, and holds a single XTDB client for its lifetime. Activities reach
  XTDB through a package-level handle installed by `activities.SetXTDB`.
- **Control Plane** (`:8091`) — read-only operator view. It renders the two demo
  moments from XTDB (`policy_evaluation` and `transfer_state_transition` rows).
  Temporal history is intentionally *not* integrated into it; XTDB is the single
  source of truth for what the audience sees.
- **LLM stub** (`:8092`) — returns deterministic triage responses so the demo is
  reproducible offline. The worker reaches it via `LLMSTUB_URL`; swap that for a
  real model endpoint to use one.

---

## Data model (XTDB)

XTDB 2.0 is schemaless — tables materialize on first `INSERT`, so seed order
matters. The seed (`xtdb/seed.sql`) establishes the world "as NSCC handed it to
us this morning":

| Table | Seeded rows | Meaning |
|-------|-------------|---------|
| `firm`              | 3 | One internal (receiving) firm + Schwab and Fidelity (external/delivering). |
| `client`            | 2 | Margaret Chen (trust), David Peterson (individual). |
| `account`           | 2 | One per client. |
| `external_identity` | 4 | How each external firm knows our clients/accounts. |
| `transfer`          | 2 | Both `PENDING` — the morning's handoff. |
| `cusip`             | 21 | 18 unrestricted equities + 3 Rule 144 restricted. |

Two more tables materialize at runtime, written by activities:

- `policy_evaluation` — one row per policy decision (FINRA 11870, AML/KYC,
  settlement). These are themselves bitemporal facts, which keeps the audit
  trail queryable later.
- `transfer_state_transition` — one row per state change. **Current state is
  derived** by reading the most recent transition by `_system_from`, *not* by
  mutating the `transfer` row. This keeps state history naturally bitemporal and
  gives the Control Plane one clean source for its saga ladder.

### The Peterson / Pedersohn mismatch

The 8848 failure is data-driven. It lives in two `external_identity` rows:

```
EID-0003  CLI-000143  ACC-000848  FIRM-GRIDDYN   ACCT-RCV-8944  David Peterson    412-88-7193
EID-0004  CLI-000143  NULL        FIRM-FIDELITY  ACCT-DLV-7782  David Pedersohn   412-88-7193
```

Same internal client, same tax ID, two different external names. The validation
activity runs the canonical FINRA 11870 join:

```sql
SELECT t._id,
       c.legal_name      AS our_name,
       ei.external_name  AS delivering_firm_name,
       CASE WHEN c.legal_name = ei.external_name THEN 'OK' ELSE 'MISMATCH' END AS validation
FROM transfer t
JOIN client c            ON c._id = t.internal_client_id
JOIN external_identity ei ON ei.internal_client_id = t.internal_client_id
                         AND ei.external_firm_id   = t.delivering_firm_id;
```

8847 returns `OK`; 8848 returns `MISMATCH`. On `MISMATCH` the activity returns
an error, which the workflow's saga handler catches.

---

## The workflow saga

`workflows/transfer.go` implements `ACATSTransferWorkflow`:

```
Validate ──▶ Screen ──▶ Settle ──▶ Amend
   │           │          │
   └───────────┴──────────┴──▶ (on error) runCompensation
                                  VoidTIF ──▶ WriteTransferState(prior → VOIDED)
```

Design points worth knowing:

- **Strictly sequential.** Each activity blocks on `.Get(ctx, nil)`, so the next
  one always observes the committed XTDB state of the previous one.
- **`priorState` tracking.** The workflow records the last successful state so
  the compensation can write the correct `(priorState → VOIDED)` transition.
  Today the only failure point is `Validate`, so `priorState` is always
  `PENDING` on the unwind path — but tracking it explicitly means future reject
  branches in Screen/Settle slot in without rewriting compensation.
- **Compensation runs in a disconnected context.** `runCompensation` uses
  `workflow.NewDisconnectedContext` so the compensating activities still execute
  after the parent context has errored.
- **Amend is special.** It runs after Settle on the happy path, but a failure in
  Amend does **not** trigger compensation. Settlement already happened — the
  transfer *is* settled — so unwinding it because a backdated audit correction
  didn't land would be wrong. Amend failure is logged loudly and the workflow
  still returns `SETTLED`.
- **Workflows can't touch XTDB directly.** Temporal forbids non-deterministic
  side effects in workflow code, so every state write initiated by the workflow
  itself (compensations, amendments) goes through a thin activity
  (`WriteTransferState`) that delegates to a helper in `activities/`.

A successful compensation returns a **nil error** with `Compensated=true`: the
workflow *succeeded* — it ran the saga to completion. Temporal shows it as
"Completed"; the failure story lives in XTDB (the `REJECTED` policy_evaluation
row plus the `VOIDED` transition). Only an *infrastructure* failure during
compensation (e.g. XTDB unreachable) returns an error with
`FinalState = COMPENSATION_FAILED`.

---

## Bitemporal mechanics (the 8847 amendment)

A workflow that runs in ~3 seconds produces system-time cuts 3 seconds apart —
visually meaningless. So 8847 includes an explicit **amendment** after
settlement: it writes a correction (an adjusted cost basis) with `_valid_from`
set to the *original settlement time* but `_system_from = now`.

That produces the textbook bitemporal result on the same fact:

- `FOR VALID_TIME AS OF <settlement>` → the **corrected** value (it was always
  meant to be true as of settlement).
- `FOR SYSTEM_TIME AS OF <settlement>` → the **original** value (that's what the
  database actually held at that instant).

The XTDB client exposes this through `QueryAsOfSystemTime` and
`QueryAsOfValidTime`. The `FOR ... AS OF TIMESTAMP '...'` clause is formatted
into the SQL text rather than parameterized — XTDB parses that clause
syntactically, and it's safe because the timestamp is a `time.Time`, never user
input.

---

## The advisory AI agent

On the 8848 rejection, the workflow runs `TriageRejection` *before* the saga
unwind, so the recommendation appears during the compensation pause. It POSTs
the rejection context to the LLM stub's `/v1/triage` endpoint and persists an
`agent_decision` row that the Control Plane can read.

The agent is deliberately **advisory and failure-tolerant**: if the stub is
down, slow, or returns garbage, triage failure is logged and swallowed — the
saga proceeds regardless. Dressing the deterministic FINRA 11870 rejection up as
an "AI judgment" would misrepresent the architecture; the agent adds a
recommendation, it does not make the compliance decision.

---

## XTDB over the Postgres wire — three gotchas

The client (`xtdb/client.go`) talks to XTDB 2.0 via `pgx`. Three non-obvious
compatibility issues shaped it; they're documented here because anyone returning
to this code will hit them.

1. **`pool.Ping()` is broken against XTDB.** pgx's `Ping` issues an empty (`;`)
   statement; standard Postgres treats it as a protocol no-op, but XTDB routes
   it through its SQL parser, which rejects it (`mismatched input '<EOF>'`) —
   the same gotcha CockroachDB hits. **Fix:** health-check with
   `QueryRow(ctx, "SELECT 1").Scan(&i)` instead.

2. **`INSERT ... RECORDS {...}` doesn't accept `$N` parameters.** XTDB's
   `RECORDS` form takes only inline literals. Parameterized binding is
   non-negotiable for safe value handling, so the client uses standard
   `INSERT INTO <table> (cols...) VALUES ($1, $2, ...)`.

3. **Extended protocol fails on parameter description.** Default pgx uses the
   extended protocol (Parse/Describe/Bind/Execute) and asks the server to
   describe parameter type OIDs. XTDB 2.0's pgwire reports zero/unknown OIDs, so
   pgx errors with `mismatched param and argument count`. **Fix:** force simple
   protocol via the DSN (`?default_query_exec_mode=simple_protocol`). pgx then
   interpolates values into the SQL text client-side and sends a single Query
   message. The tradeoff (full parse per call, no statement caching) is
   irrelevant at demo throughput. This is why every `XTDB_DSN` must include that
   parameter.

The client holds a `pgxpool` (modest `MaxConns`), created once at startup and
kept for the process lifetime; all methods are safe for concurrent use by both
the worker's activities and the Control Plane's pollers.

---

## Demo-only concessions

A few things in the code exist purely so the story lands on stage, and are
flagged in comments for production removal:

- **`workflow.Sleep(800ms)` between compensation steps** — real Temporal
  activities fire sub-second, so the unwind would happen faster than an audience
  can read. The sleeps slow it down; they are honest about *what* happens, just
  paced for visibility.
- **The Front Desk renders 8848 cleanly** — `David Pedersohn` shows on the form
  with no flag or warning color. The audience is not shown the cause of the
  failure up front; the Control Plane is what surfaces the diff, side by side,
  once validation discovers it at runtime.

These are intentional and called out so they're never mistaken for production
behavior.
