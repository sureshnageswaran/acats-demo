// File: acats-demo/cmd/xtdbsmoke/smoke.go
//
// Smoke test for the xtdb package. Five checks, each gated on the
// previous so failures surface as early as possible.
//
//  1. Insert + Query round-trip on cusips (basic write/read).
//  2. Bitemporal read via FOR SYSTEM_TIME AS OF — write v1, capture ts,
//     overwrite to v2, query as-of ts, expect v1.
//  3. Bitemporal read via FOR VALID_TIME AS OF — write two valid-time
//     versions of the same _id, query each and expect each.
//  4. Timestamp column scan — read _system_from / _valid_from as
//     time.Time and verify they're sensible.
//  5. Array column scan — read transfer.asset_list (TEXT[]) into
//     []string from one of the seeded transfers.
//
// Re-runnable: XTDB upserts on _id, so writes overwrite the same rows
// each run.
//
// Table choice: writes go to `cusips` (plural) to keep the smoke test
// isolated from the production `cusip` catalog populated by the seed.
// Drop the cusips table between runs if you want a fully clean slate;
// otherwise bitemporal history simply accumulates underneath, which is
// also fine.
//
// Run from project root:
//
//	go run ./cmd/xtdbsmoke
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"acats-demo/xtdb"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c, err := xtdb.Connect(ctx, xtdb.DefaultDSN)
	if err != nil {
		log.Fatalln("connect failed:", err)
	}
	defer c.Close()
	log.Println("connected to:", xtdb.DefaultDSN)

	step("1. basic insert + read", func() error { return testBasicRoundTrip(ctx, c) })
	step("2. FOR SYSTEM_TIME AS OF", func() error { return testSystemTimeAsOf(ctx, c) })
	step("3. FOR VALID_TIME AS OF", func() error { return testValidTimeAsOf(ctx, c) })
	step("4. timestamp column scan", func() error { return testTimestampScan(ctx, c) })
	step("5. array column scan", func() error { return testArrayScan(ctx, c) })

	fmt.Println("\n✓ all xtdb smoke tests passed")
}

// step runs a named check and aborts the program on failure with the
// step name in the error so we know what broke.
func step(name string, fn func() error) {
	fmt.Printf("\n── %s ───────────────────────────────────────────\n", name)
	if err := fn(); err != nil {
		log.Fatalf("FAILED %s: %v", name, err)
	}
}

// ─── 1. basic insert + read ───────────────────────────────────────────────

func testBasicRoundTrip(ctx context.Context, c *xtdb.Client) error {
	row := map[string]any{
		"_id":         "78433H501",
		"asset_class": "ETF",
		"issuer":      "NEOS Enhanced Income 1-3 Month T-Bill ETF",
		"restriction": "NONE",
		"ticker":      "CSHI",
	}
	if err := c.Insert(ctx, "cusips", row); err != nil {
		return fmt.Errorf("insert: %w", err)
	}
	fmt.Println("  inserted 78433H501 CSHI")

	var id, ticker string
	err := c.QueryRow(ctx,
		`SELECT _id, ticker FROM cusips WHERE _id = $1`,
		"78433H501",
	).Scan(&id, &ticker)
	if err != nil {
		return fmt.Errorf("read back: %w", err)
	}
	if id != "78433H501" || ticker != "CSHI" {
		return fmt.Errorf("read mismatch: got id=%q ticker=%q", id, ticker)
	}
	fmt.Printf("  read back  78433H501 %s\n", ticker)
	return nil
}

// ─── 2. FOR SYSTEM_TIME AS OF ─────────────────────────────────────────────

// Write v1, capture wall-clock, sleep briefly, overwrite to v2. Then a
// FOR SYSTEM_TIME AS OF the captured timestamp must return v1; a current
// read must return v2. This is the regulatory-examination pattern: "as
// of last Tuesday, what did we have on file?"
func testSystemTimeAsOf(ctx context.Context, c *xtdb.Client) error {
	const id = "SMOKE-CUSIP-SYS"

	// v1 — issuer = "Original Issuer Inc."
	v1 := map[string]any{
		"_id":         id,
		"asset_class": "EQUITY",
		"issuer":      "Original Issuer Inc.",
		"restriction": "NONE",
		"ticker":      "ORIG",
	}
	if err := c.Insert(ctx, "cusips", v1); err != nil {
		return fmt.Errorf("insert v1: %w", err)
	}
	// XTDB stamps system_time = now() at INSERT. The cut we want is
	// AFTER v1 lands but BEFORE v2 lands. We grab now+a-bit.
	cut := time.Now().UTC()
	fmt.Printf("  v1 written, cut captured at %s\n", cut.Format(time.RFC3339Nano))

	// Pause so v2's system_time is strictly after `cut`. XTDB's clock
	// resolution is sub-millisecond but a 250ms gap removes any chance
	// of the two writes landing within the same indexed instant.
	time.Sleep(250 * time.Millisecond)

	// v2 — issuer = "Updated Issuer LLC"
	v2 := map[string]any{
		"_id":         id,
		"asset_class": "EQUITY",
		"issuer":      "Updated Issuer LLC",
		"restriction": "NONE",
		"ticker":      "UPDT",
	}
	if err := c.Insert(ctx, "cusips", v2); err != nil {
		return fmt.Errorf("insert v2: %w", err)
	}
	fmt.Println("  v2 written")

	// Read 1: as of the cut → should see v1.
	var asOfIssuer, asOfTicker string
	rows, err := c.QueryAsOfSystemTime(ctx,
		`SELECT issuer, ticker FROM cusips %s WHERE _id = $1`,
		cut, id,
	)
	if err != nil {
		return fmt.Errorf("query as-of cut: %w", err)
	}
	if !rows.Next() {
		rows.Close()
		return fmt.Errorf("query as-of cut: no rows (rows.Err: %v)", rows.Err())
	}
	if err := rows.Scan(&asOfIssuer, &asOfTicker); err != nil {
		rows.Close()
		return fmt.Errorf("scan as-of cut: %w", err)
	}
	rows.Close()
	fmt.Printf("  as-of  %s → issuer=%q ticker=%q\n", cut.Format("15:04:05.000"), asOfIssuer, asOfTicker)

	// Read 2: now → should see v2.
	var nowIssuer, nowTicker string
	if err := c.QueryRow(ctx,
		`SELECT issuer, ticker FROM cusips WHERE _id = $1`, id,
	).Scan(&nowIssuer, &nowTicker); err != nil {
		return fmt.Errorf("query now: %w", err)
	}
	fmt.Printf("  now           → issuer=%q ticker=%q\n", nowIssuer, nowTicker)

	if asOfIssuer != "Original Issuer Inc." {
		return fmt.Errorf("system-time-as-of returned %q, expected v1 'Original Issuer Inc.'", asOfIssuer)
	}
	if nowIssuer != "Updated Issuer LLC" {
		return fmt.Errorf("system-time current returned %q, expected v2 'Updated Issuer LLC'", nowIssuer)
	}
	fmt.Println("  ✓ same query, two system-time cuts, two answers")
	return nil
}

// ─── 3. FOR VALID_TIME AS OF ──────────────────────────────────────────────

// Valid-time is the "when was this true in the world" axis. Write two
// rows for the same _id with explicit _valid_from set to T1 (one year
// ago) and T2 (yesterday). Read FOR VALID_TIME AS OF each and expect
// the appropriate version.
//
// This is the amendment pattern: "we recorded today that as of last
// year, the cost basis was X" — the system-time of the write is now,
// but the valid-time is then.
func testValidTimeAsOf(ctx context.Context, c *xtdb.Client) error {
	const id = "SMOKE-CUSIP-VLD"

	now := time.Now().UTC()
	t1 := now.AddDate(-1, 0, 0)        // a year ago
	t2 := now.AddDate(0, 0, -1)        // yesterday
	mid := now.AddDate(0, -6, 0)       // ~six months ago, between t1 and t2
	afterT2 := now.Add(-1 * time.Hour) // an hour ago, after t2

	// Row A: valid from t1.
	a := map[string]any{
		"_id":         id,
		"asset_class": "EQUITY",
		"issuer":      "Acme Corp (legacy name)",
		"restriction": "NONE",
		"ticker":      "ACME",
		"_valid_from": t1,
	}
	if err := c.Insert(ctx, "cusips", a); err != nil {
		return fmt.Errorf("insert A: %w", err)
	}
	fmt.Printf("  row A written, _valid_from = %s\n", t1.Format("2006-01-02"))

	// Row B: valid from t2 (overrides A from t2 onward).
	b := map[string]any{
		"_id":         id,
		"asset_class": "EQUITY",
		"issuer":      "Acme Holdings Inc.",
		"restriction": "NONE",
		"ticker":      "ACMH",
		"_valid_from": t2,
	}
	if err := c.Insert(ctx, "cusips", b); err != nil {
		return fmt.Errorf("insert B: %w", err)
	}
	fmt.Printf("  row B written, _valid_from = %s\n", t2.Format("2006-01-02"))

	// Read at `mid` (between t1 and t2) — should see A.
	gotA, err := readIssuerValidAt(ctx, c, id, mid)
	if err != nil {
		return fmt.Errorf("read at mid: %w", err)
	}
	fmt.Printf("  valid-as-of %s → %q\n", mid.Format("2006-01-02"), gotA)

	// Read at `afterT2` (after t2) — should see B.
	gotB, err := readIssuerValidAt(ctx, c, id, afterT2)
	if err != nil {
		return fmt.Errorf("read at afterT2: %w", err)
	}
	fmt.Printf("  valid-as-of %s → %q\n", afterT2.Format("2006-01-02"), gotB)

	if gotA != "Acme Corp (legacy name)" {
		return fmt.Errorf("valid-time at mid returned %q, expected A 'Acme Corp (legacy name)'", gotA)
	}
	if gotB != "Acme Holdings Inc." {
		return fmt.Errorf("valid-time at afterT2 returned %q, expected B 'Acme Holdings Inc.'", gotB)
	}
	fmt.Println("  ✓ same _id, two valid-time cuts, two answers")
	return nil
}

func readIssuerValidAt(ctx context.Context, c *xtdb.Client, id string, at time.Time) (string, error) {
	rows, err := c.QueryAsOfValidTime(ctx,
		`SELECT issuer FROM cusips %s WHERE _id = $1`,
		at, id,
	)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", err
		}
		return "", errors.New("no rows")
	}
	var issuer string
	if err := rows.Scan(&issuer); err != nil {
		return "", err
	}
	return issuer, nil
}

// ─── 4. timestamp column scan ─────────────────────────────────────────────

// XTDB exposes _system_from and _valid_from on every row. Scan them
// into time.Time and sanity-check they're recent and non-zero. This
// confirms pgx's text-protocol decoder maps XTDB's timestamp encoding
// into time.Time without a registration.
//
// Reads back the row written by step 1 (78433H501 / CSHI), which was
// written moments ago — so _system_from should be within the last few
// seconds.
func testTimestampScan(ctx context.Context, c *xtdb.Client) error {
	var systemFrom, validFrom time.Time
	err := c.QueryRow(ctx,
		`SELECT _system_from, _valid_from FROM cusips WHERE _id = $1`,
		"78433H501",
	).Scan(&systemFrom, &validFrom)
	if err != nil {
		return fmt.Errorf("scan timestamps: %w", err)
	}
	fmt.Printf("  _system_from = %s\n", systemFrom.Format(time.RFC3339Nano))
	fmt.Printf("  _valid_from  = %s\n", validFrom.Format(time.RFC3339Nano))

	if systemFrom.IsZero() || validFrom.IsZero() {
		return fmt.Errorf("zero timestamp returned (system=%v valid=%v)", systemFrom, validFrom)
	}
	if time.Since(systemFrom) > time.Hour {
		return fmt.Errorf("_system_from suspiciously old: %s (now=%s)", systemFrom, time.Now())
	}
	fmt.Println("  ✓ timestamps scan into time.Time")
	return nil
}

// ─── 5. array column scan ─────────────────────────────────────────────────

// transfer.asset_list is seeded as TEXT[]. pgx scans Postgres text[]
// into []string natively (via pgtype.Array). Confirm one of the seeded
// transfers comes back with a populated slice.
//
// If pgx can't decode the array under simple protocol, the error here
// will tell us what type code XTDB is actually sending so we can
// register a custom decoder later.
func testArrayScan(ctx context.Context, c *xtdb.Client) error {
	var assets []string
	err := c.QueryRow(ctx,
		`SELECT asset_list FROM transfer WHERE _id = $1`,
		"ACATS-TRF-8847",
	).Scan(&assets)
	if err != nil {
		// If this fails with a decode error, the message will tell us
		// what shape XTDB is sending. Surface it verbatim.
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) {
			return fmt.Errorf("xtdb error: %s (code %s)", pgErr.Message, pgErr.Code)
		}
		return fmt.Errorf("scan asset_list: %w", err)
	}
	fmt.Printf("  asset_list len = %d\n", len(assets))
	if len(assets) > 0 {
		fmt.Printf("  first 3       = %v\n", assets[:min(3, len(assets))])
	}
	if len(assets) != 17 {
		return fmt.Errorf("expected 17 assets in 8847, got %d", len(assets))
	}
	fmt.Println("  ✓ TEXT[] scans into []string")
	return nil
}
