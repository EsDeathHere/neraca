package payments

import (
	"context"
	"encoding/csv"
	"io"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/EsDeathHere/neraca/internal/apperr"
	"github.com/EsDeathHere/neraca/internal/store"
)

// The simulator stands in for a real payment provider so the whole flow can
// be demonstrated locally, including the failures reconciliation exists for.

type SimSettle struct {
	Outcome string `json:"outcome"` // succeeded or failed
	// SettledAmount, when set, is what the provider's settlement report says
	// it settled, while its webhook still confirms the payment amount. This is
	// the discrepancy reconciliation exists to catch.
	SettledAmount *int64 `json:"settled_amount"`
	// DropWebhook simulates the provider's webhook never arriving.
	DropWebhook bool `json:"drop_webhook"`
}

// SimulateSettlement records what the provider believes happened and, unless
// told to drop it, delivers the provider webhook for it.
func SimulateSettlement(ctx context.Context, tx pgx.Tx, paymentID string, s SimSettle) (*Payment, error) {
	if s.Outcome != Succeeded && s.Outcome != Failed {
		return nil, apperr.Invalid("outcome must be succeeded or failed")
	}
	p, err := Get(ctx, tx, paymentID)
	if err != nil {
		return nil, err
	}
	amount := p.Amount
	if s.SettledAmount != nil {
		if *s.SettledAmount <= 0 {
			return nil, apperr.Invalid("settled_amount must be positive")
		}
		amount = *s.SettledAmount
	}
	if _, err := tx.Exec(ctx, `INSERT INTO sim_provider_payments (provider_ref, amount, currency, status)
		VALUES ($1, $2, $3, $4) ON CONFLICT (provider_ref) DO UPDATE SET amount = $2, status = $4`,
		p.ProviderRef, amount, p.Currency, s.Outcome); err != nil {
		return nil, err
	}
	if s.DropWebhook {
		return p, nil
	}
	return ApplyProviderEvent(ctx, tx, ProviderEvent{ProviderRef: p.ProviderRef, Status: s.Outcome, Amount: p.Amount, Currency: p.Currency})
}

// WriteSimReport writes the provider's settlement report as CSV, in the same
// format reconciliation accepts.
func WriteSimReport(ctx context.Context, db store.DB, w io.Writer) error {
	rows, err := db.Query(ctx, `SELECT provider_ref, amount, currency, status FROM sim_provider_payments
		WHERE status = 'succeeded' ORDER BY created_at`)
	if err != nil {
		return err
	}
	defer rows.Close()
	cw := csv.NewWriter(w)
	cw.Write([]string{"provider_ref", "amount", "currency", "status"})
	for rows.Next() {
		var ref, cur, status string
		var amount int64
		if err := rows.Scan(&ref, &amount, &cur, &status); err != nil {
			return err
		}
		cw.Write([]string{ref, strconv.FormatInt(amount, 10), cur, status})
	}
	cw.Flush()
	if err := rows.Err(); err != nil {
		return err
	}
	return cw.Error()
}
