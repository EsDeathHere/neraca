// Package recon reconciles the ledger against a payment provider's settlement
// report: every payment the provider says it settled must be booked in the
// ledger for the same amount, and every booked payment must appear in the report.
package recon

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/EsDeathHere/neraca/internal/apperr"
	"github.com/EsDeathHere/neraca/internal/id"
	"github.com/EsDeathHere/neraca/internal/payments"
	"github.com/EsDeathHere/neraca/internal/store"
)

const (
	Matched         = "matched"
	MissingInLedger = "missing_in_ledger" // provider settled it, ledger did not book it
	AmountMismatch  = "amount_mismatch"
	MissingInReport = "missing_in_report" // ledger booked it, provider never settled it
)

const maxRows = 100_000

type Row struct {
	ProviderRef string
	Amount      int64
	Currency    string
}

type Run struct {
	ID         string    `json:"id"`
	Rows       int       `json:"rows"`
	Matched    int       `json:"matched"`
	Mismatched int       `json:"mismatched"`
	CreatedAt  time.Time `json:"created_at"`
	Items      []Item    `json:"items,omitempty"`
}

type Item struct {
	ID           int64      `json:"id"`
	RunID        string     `json:"run_id"`
	Kind         string     `json:"kind"`
	ProviderRef  string     `json:"provider_ref"`
	PaymentID    *string    `json:"payment_id"`
	ReportAmount *int64     `json:"report_amount"`
	LedgerAmount *int64     `json:"ledger_amount"`
	Currency     string     `json:"currency"`
	ResolvedAt   *time.Time `json:"resolved_at"`
}

// ParseCSV reads provider_ref,amount,currency,status rows (header required).
// Only succeeded rows count as settled.
func ParseCSV(r io.Reader) ([]Row, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = 4
	header, err := cr.Read()
	if err != nil {
		return nil, apperr.Invalid("report is empty or not CSV")
	}
	if strings.Join(header, ",") != "provider_ref,amount,currency,status" {
		return nil, apperr.Invalid("header must be provider_ref,amount,currency,status")
	}
	var out []Row
	seen := map[string]bool{}
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, apperr.Invalid("line %d: %v", line, err)
		}
		if len(out) >= maxRows {
			return nil, apperr.Invalid("report is limited to %d rows", maxRows)
		}
		amount, err := strconv.ParseInt(rec[1], 10, 64)
		if err != nil || amount <= 0 {
			return nil, apperr.Invalid("line %d: amount must be a positive integer", line)
		}
		if rec[0] == "" || len(rec[2]) != 3 {
			return nil, apperr.Invalid("line %d: provider_ref and a 3-letter currency are required", line)
		}
		if seen[rec[0]] {
			return nil, apperr.Invalid("line %d: provider_ref %s appears twice", line, rec[0])
		}
		seen[rec[0]] = true
		if rec[3] == "succeeded" {
			out = append(out, Row{ProviderRef: rec[0], Amount: amount, Currency: rec[2]})
		}
	}
}

// Reconcile compares the report with the ledger and stores the result.
// Matched payments get reconciled_at so later runs only look at new ones.
func Reconcile(ctx context.Context, tx pgx.Tx, rows []Row) (*Run, error) {
	// shortcut: loads all unreconciled succeeded payments into memory; fine to ~1M rows, stream by date window beyond that.
	dbRows, err := tx.Query(ctx, `SELECT id, provider_ref, amount, currency, status, reconciled_at IS NOT NULL
		FROM payments WHERE provider_ref = ANY($1) OR (status = 'succeeded' AND reconciled_at IS NULL)`, refs(rows))
	if err != nil {
		return nil, err
	}
	type pay struct {
		id, ref, cur, status string
		amount               int64
		reconciled           bool
	}
	byRef := map[string]*pay{}
	for dbRows.Next() {
		var p pay
		if err := dbRows.Scan(&p.id, &p.ref, &p.amount, &p.cur, &p.status, &p.reconciled); err != nil {
			return nil, err
		}
		byRef[p.ref] = &p
	}
	if err := dbRows.Err(); err != nil {
		return nil, err
	}

	run := Run{ID: id.New("rec"), Rows: len(rows), CreatedAt: time.Now().UTC()}
	var matchedIDs []string
	for _, r := range rows {
		p := byRef[r.ProviderRef]
		it := Item{RunID: run.ID, ProviderRef: r.ProviderRef, Currency: r.Currency, ReportAmount: &r.Amount}
		switch {
		case p == nil || p.status != payments.Succeeded:
			it.Kind = MissingInLedger
			if p != nil {
				it.PaymentID = &p.id
			}
		case p.amount != r.Amount || p.cur != r.Currency:
			it.Kind, it.PaymentID, it.LedgerAmount = AmountMismatch, &p.id, &p.amount
		default:
			it.Kind, it.PaymentID, it.LedgerAmount = Matched, &p.id, &p.amount
			if !p.reconciled {
				matchedIDs = append(matchedIDs, p.id)
			}
		}
		if p != nil {
			p.reconciled = true // seen in the report
		}
		run.Items = append(run.Items, it)
	}
	for _, p := range byRef {
		if p.status == payments.Succeeded && !p.reconciled {
			run.Items = append(run.Items, Item{RunID: run.ID, Kind: MissingInReport, ProviderRef: p.ref,
				PaymentID: &p.id, LedgerAmount: &p.amount, Currency: p.cur})
		}
	}
	for _, it := range run.Items {
		if it.Kind == Matched {
			run.Matched++
		} else {
			run.Mismatched++
		}
	}

	if _, err := tx.Exec(ctx, `INSERT INTO reconciliation_runs (id, rows, matched, mismatched, created_at) VALUES ($1, $2, $3, $4, $5)`,
		run.ID, run.Rows, run.Matched, run.Mismatched, run.CreatedAt); err != nil {
		return nil, err
	}
	_, err = tx.CopyFrom(ctx, pgx.Identifier{"reconciliation_items"},
		[]string{"run_id", "kind", "provider_ref", "payment_id", "report_amount", "ledger_amount", "currency"},
		pgx.CopyFromSlice(len(run.Items), func(i int) ([]any, error) {
			it := run.Items[i]
			return []any{it.RunID, it.Kind, it.ProviderRef, it.PaymentID, it.ReportAmount, it.LedgerAmount, it.Currency}, nil
		}))
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE payments SET reconciled_at = now() WHERE id = ANY($1)`, matchedIDs); err != nil {
		return nil, err
	}
	return GetRun(ctx, tx, run.ID)
}

func refs(rows []Row) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.ProviderRef
	}
	return out
}

const itemCols = `id, run_id, kind, provider_ref, payment_id, report_amount, ledger_amount, currency, resolved_at`

func GetRun(ctx context.Context, db store.DB, runID string) (*Run, error) {
	var r Run
	err := db.QueryRow(ctx, `SELECT id, rows, matched, mismatched, created_at FROM reconciliation_runs WHERE id = $1`, runID).
		Scan(&r.ID, &r.Rows, &r.Matched, &r.Mismatched, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("reconciliation run", runID)
	}
	if err != nil {
		return nil, err
	}
	// Problems first, then matches.
	rows, err := db.Query(ctx, `SELECT `+itemCols+` FROM reconciliation_items WHERE run_id = $1
		ORDER BY kind = 'matched', id LIMIT 5000`, runID)
	if err != nil {
		return nil, err
	}
	r.Items, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Item])
	if r.Items == nil {
		r.Items = []Item{}
	}
	return &r, err
}

func ListRuns(ctx context.Context, db store.DB, limit int) ([]Run, error) {
	rows, err := db.Query(ctx, `SELECT id, rows, matched, mismatched, created_at FROM reconciliation_runs ORDER BY id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Run, error) {
		var run Run
		err := r.Scan(&run.ID, &run.Rows, &run.Matched, &run.Mismatched, &run.CreatedAt)
		return run, err
	})
}

// Resolve closes an exception. A payment the provider settled but the ledger
// missed (usually a lost webhook) is booked now from the report; other kinds
// need a human decision outside the system and are only marked resolved.
func Resolve(ctx context.Context, tx pgx.Tx, itemID int64) (*Item, error) {
	rows, err := tx.Query(ctx, `SELECT `+itemCols+` FROM reconciliation_items WHERE id = $1 FOR UPDATE`, itemID)
	if err != nil {
		return nil, err
	}
	it, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Item])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("reconciliation item", strconv.FormatInt(itemID, 10))
	}
	if err != nil {
		return nil, err
	}
	if it.Kind == Matched || it.ResolvedAt != nil {
		return nil, apperr.New(409, "nothing_to_resolve", "item %d is matched or already resolved", itemID)
	}
	if it.Kind == MissingInLedger && it.PaymentID != nil {
		p, err := payments.ApplyProviderEvent(ctx, tx, payments.ProviderEvent{
			ProviderRef: it.ProviderRef, Status: payments.Succeeded, Amount: *it.ReportAmount, Currency: it.Currency})
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE payments SET reconciled_at = now() WHERE id = $1`, p.ID); err != nil {
			return nil, err
		}
	}
	err = tx.QueryRow(ctx, `UPDATE reconciliation_items SET resolved_at = now() WHERE id = $1 RETURNING resolved_at`, itemID).Scan(&it.ResolvedAt)
	return &it, err
}
