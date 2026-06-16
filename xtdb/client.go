// File: acats-demo/xtdb/client.go
//
// XTDB 2.0 client wrapper for the ACATS demo.
//
// Talks to XTDB over the Postgres wire protocol via pgx. Used by:
//   - the worker / activities (state transitions, policy evaluations,
//     reads against external_identity for validation, amendment writes)
//   - the Control Plane backend (reads only — current state, xt.txs feed,
//     and FOR SYSTEM_TIME AS OF queries for the 8847 bitemporal panel)
//
// Connection lifecycle: callers create a *Client at startup and keep it
// for the lifetime of the process. Internally it holds a pgxpool, so
// concurrent activity executions and concurrent feed pollers are safe.
package xtdb

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DefaultDSN is the local XTDB Postgres-wire endpoint on the demo box.
// XTDB 2.0 doesn't require a username/password for the demo configuration;
// the database name is conventionally "xtdb".
//
// We force pgx into simple-protocol mode via the DSN. Default pgx uses
// the extended protocol (Parse / Bind / Execute), which on every
// parameterized query asks the server to "describe" the prepared
// statement and report the parameter type OIDs. XTDB 2.0's pgwire
// implementation reports zero/unknown OIDs for the parameters
// (xtdb#3588), and pgx then refuses to bind with "mismatched param and
// argument count" because it sees N args but the server claimed zero
// params. Simple protocol skips the describe step entirely: pgx
// interpolates the values into the SQL text client-side and sends one
// Query message. XTDB just sees a complete statement with literal values
// and is happy. Same workaround SFTPGo / others use against PgBouncer.
const DefaultDSN = "postgres://xtdb@localhost:5432/xtdb?default_query_exec_mode=simple_protocol"

// Client is a thin wrapper around a pgx connection pool pointed at XTDB.
//
// All methods are safe for concurrent use.
type Client struct {
	pool *pgxpool.Pool
}

// Connect dials XTDB and returns a ready Client. Pass DefaultDSN unless
// you have a reason not to.
func Connect(ctx context.Context, dsn string) (*Client, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("xtdb: parse dsn: %w", err)
	}
	// Modest pool — the demo has at most a handful of concurrent callers
	// (worker activities + Control Plane pollers). Bigger pools just hide
	// bugs.
	cfg.MaxConns = 8
	cfg.MinConns = 1
	cfg.MaxConnIdleTime = 5 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("xtdb: dial: %w", err)
	}

	// Verify the connection now rather than on first query — fail fast at
	// startup, before activities try to run against a dead DB.
	//
	// Note: we deliberately do NOT use pool.Ping(). pgx's Ping issues an
	// empty (";") statement, which standard Postgres treats as a no-op
	// at the protocol level but XTDB 2.0 routes through its SQL parser,
	// which then rejects it for being empty. Same gotcha CockroachDB
	// hits with pgx.Ping. A trivial real query parses cleanly everywhere.
	var one int
	if err := pool.QueryRow(ctx, "SELECT 1").Scan(&one); err != nil {
		pool.Close()
		return nil, fmt.Errorf("xtdb: connectivity check: %w", err)
	}

	return &Client{pool: pool}, nil
}

// Close releases all pooled connections.
func (c *Client) Close() {
	if c.pool != nil {
		c.pool.Close()
	}
}

// Insert writes a single row to the named table.
//
// Uses the standard SQL `INSERT INTO <table> (cols...) VALUES ($1, $2, ...)`
// form. We tried `INSERT INTO <table> RECORDS {...}` first — that's the
// shape shown in XTDB's Go driver examples — but RECORDS only accepts
// inline literals, not $N placeholders, and parameterized binding is
// non-negotiable for safe value handling.
//
// Tables in XTDB 2.0 are schemaless and materialize on first INSERT, so
// callers can write to a table that doesn't exist yet (the
// policy_evaluation table will be created this way the first time the
// validation activity runs).
//
// The row map MUST contain a "_id" key — XTDB requires it on every row.
//
// Example:
//
//	err := c.Insert(ctx, "policy_evaluation", map[string]any{
//	    "_id":          "PEV-" + uuid,
//	    "transfer_id":  "ACATS-TRF-8848",
//	    "policy_code":  "FINRA_11870",
//	    "outcome":      "REJECTED",
//	    "details":      "name mismatch: David Peterson vs David Pedersohn",
//	    "evaluated_by": "ValidateAndSubmitTIF",
//	})
func (c *Client) Insert(ctx context.Context, table string, row map[string]any) error {
	if _, ok := row["_id"]; !ok {
		return fmt.Errorf("xtdb: insert %s: row missing _id", table)
	}

	// Stable column order so generated SQL is readable in logs and args
	// line up with placeholders deterministically.
	cols := make([]string, 0, len(row))
	for k := range row {
		cols = append(cols, k)
	}
	sortStrings(cols)

	args := make([]any, 0, len(row))
	colList := make([]string, 0, len(row))
	placeholders := make([]string, 0, len(row))
	for i, col := range cols {
		colList = append(colList, quoteIdent(col))
		placeholders = append(placeholders, fmt.Sprintf("$%d", i+1))
		args = append(args, row[col])
	}

	sql := fmt.Sprintf(
		"INSERT INTO %s (%s) VALUES (%s)",
		quoteIdent(table),
		strings.Join(colList, ", "),
		strings.Join(placeholders, ", "),
	)

	if _, err := c.pool.Exec(ctx, sql, args...); err != nil {
		return fmt.Errorf("xtdb: insert %s: %w", table, err)
	}
	return nil
}

// Query runs an arbitrary read query and returns the rows. The caller is
// responsible for closing the returned rows.
//
// This is the right call for reads-as-of-now: the canonical
// external_identity join inside validation, the workflow ladder pull,
// "give me the current state of transfer X", and so on.
func (c *Client) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	rows, err := c.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("xtdb: query: %w", err)
	}
	return rows, nil
}

// QueryRow is the single-row variant of Query. Returns pgx.ErrNoRows if
// the query returns nothing.
func (c *Client) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return c.pool.QueryRow(ctx, sql, args...)
}

// QueryAsOfSystemTime runs a read query against XTDB at a specific
// system_time cut. This is the bitemporal replay primitive used by the
// Control Plane's 8847 panel.
//
// The caller passes a SQL statement with a single %s placeholder where
// the FOR SYSTEM_TIME AS OF clause should go. Example:
//
//	sql := `SELECT _id, state, settled_at
//	          FROM transfer %s
//	         WHERE _id = $1`
//	rows, err := c.QueryAsOfSystemTime(ctx, sql, t1, "ACATS-TRF-8847")
//
// We can't bind the timestamp as a $N parameter because XTDB parses the
// FOR SYSTEM_TIME AS OF clause at SQL-syntax level — it has to be
// literal text in the statement. Formatting it ourselves is safe because
// `at` is a time.Time controlled by the caller, not a string from
// untrusted input.
func (c *Client) QueryAsOfSystemTime(ctx context.Context, sqlWithPlaceholder string, at time.Time, args ...any) (pgx.Rows, error) {
	clause := fmt.Sprintf("FOR SYSTEM_TIME AS OF TIMESTAMP '%s'", at.UTC().Format("2006-01-02 15:04:05.000000"))
	sql := fmt.Sprintf(sqlWithPlaceholder, clause)
	rows, err := c.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("xtdb: query as-of %s: %w", at.Format(time.RFC3339), err)
	}
	return rows, nil
}

// QueryAsOfValidTime is the dual of QueryAsOfSystemTime — same shape, but
// for the valid_time axis. Used when we want to ask "what was true *in
// the world* at time T", regardless of when we recorded it.
//
// The amendment story for 8847 is the canonical case: write a correction
// with valid_time set to the original settlement time but system_time =
// now. A FOR VALID_TIME AS OF query at the original settlement time
// returns the corrected answer; a FOR SYSTEM_TIME AS OF query at the
// original settlement time returns the original answer.
func (c *Client) QueryAsOfValidTime(ctx context.Context, sqlWithPlaceholder string, at time.Time, args ...any) (pgx.Rows, error) {
	clause := fmt.Sprintf("FOR VALID_TIME AS OF TIMESTAMP '%s'", at.UTC().Format("2006-01-02 15:04:05.000000"))
	sql := fmt.Sprintf(sqlWithPlaceholder, clause)
	rows, err := c.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("xtdb: query valid-as-of %s: %w", at.Format(time.RFC3339), err)
	}
	return rows, nil
}

// Pool exposes the underlying pgxpool for callers that need it (e.g. the
// Control Plane's xt.txs poller, which wants raw pgx access for cursor-
// based iteration). Most callers should prefer the typed methods above.
func (c *Client) Pool() *pgxpool.Pool {
	return c.pool
}

// ─── helpers ────────────────────────────────────────────────────────────

// quoteIdent wraps an identifier (table or column name) appropriately for
// XTDB. Identifiers that look safe (lowercase + underscore + digits) pass
// through unquoted; anything else gets double-quoted with internal quotes
// escaped. This matches PostgreSQL identifier rules, which XTDB inherits.
func quoteIdent(name string) string {
	if isSimpleIdent(name) {
		return name
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func isSimpleIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r == '_':
		case i > 0 && r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// sortStrings is an in-place ascending sort. Inlined to keep this file
// dependency-free beyond pgx.
func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j-1] > s[j]; j-- {
			s[j-1], s[j] = s[j], s[j-1]
		}
	}
}
