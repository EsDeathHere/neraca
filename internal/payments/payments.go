// Package payments tracks incoming card/bank payments from a payment provider
// and books them into the ledger when the provider confirms them.
package payments

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/EsDeathHere/neraca/internal/apperr"
	"github.com/EsDeathHere/neraca/internal/id"
	"github.com/EsDeathHere/neraca/internal/ledger"
	"github.com/EsDeathHere/neraca/internal/store"
	"github.com/EsDeathHere/neraca/internal/webhook"
)

const (
	Pending   = "pending"
	Succeeded = "succeeded"
	Failed    = "failed"
)

// ClearingAccount is the asset account holding money the provider owes us
// until it pays out. One per currency, created on first use.
func ClearingAccount(currency string) string { return "sys_provider_clearing_" + currency }

type Payment struct {
	ID            string     `json:"id"`
	AccountID     string     `json:"account_id"`
	Amount        int64      `json:"amount"`
	Currency      string     `json:"currency"`
	Status        string     `json:"status"`
	ProviderRef   string     `json:"provider_ref"`
	TransactionID *string    `json:"transaction_id"`
	ReconciledAt  *time.Time `json:"reconciled_at"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

const cols = `id, account_id, amount, currency, status, provider_ref, transaction_id, reconciled_at, created_at, updated_at`

// Create registers a payment we expect the provider to collect. Nothing is
// booked until the provider confirms it.
func Create(ctx context.Context, tx pgx.Tx, accountID string, amount int64) (*Payment, error) {
	if amount <= 0 || amount > 1e15 {
		return nil, apperr.Invalid("amount must be a positive integer in minor units")
	}
	acct, err := ledger.GetAccount(ctx, tx, accountID)
	if err != nil {
		return nil, err
	}
	if err := ledger.EnsureSystemAccount(ctx, tx, ClearingAccount(acct.Currency),
		"Provider clearing "+acct.Currency, acct.Currency, ledger.Debit); err != nil {
		return nil, err
	}
	pid := id.New("pay")
	rows, err := tx.Query(ctx, `INSERT INTO payments (id, account_id, amount, currency, provider_ref)
		VALUES ($1, $2, $3, $4, $5) RETURNING `+cols, pid, acct.ID, amount, acct.Currency, "sim_"+pid[4:])
	if err != nil {
		return nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Payment])
	if err != nil {
		return nil, err
	}
	return &p, webhook.Emit(ctx, tx, "payment.created", p)
}

func Get(ctx context.Context, db store.DB, paymentID string) (*Payment, error) {
	rows, err := db.Query(ctx, `SELECT `+cols+` FROM payments WHERE id = $1`, paymentID)
	if err != nil {
		return nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Payment])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("payment", paymentID)
	}
	return &p, err
}

func List(ctx context.Context, db store.DB, before string, limit int) ([]Payment, error) {
	rows, err := db.Query(ctx, `SELECT `+cols+` FROM payments WHERE ($1 = '' OR id < $1) ORDER BY id DESC LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Payment])
}

// ProviderEvent is what the provider tells us about a payment.
type ProviderEvent struct {
	ProviderRef string `json:"provider_ref"`
	Status      string `json:"status"`
	Amount      int64  `json:"amount"`
	Currency    string `json:"currency"`
}

// ApplyProviderEvent moves a pending payment to its final status. Providers
// deliver webhooks at least once and sometimes out of order, so a repeat of
// the status already recorded is a no-op, and a contradicting status is
// rejected instead of silently overwriting money movement.
func ApplyProviderEvent(ctx context.Context, tx pgx.Tx, ev ProviderEvent) (*Payment, error) {
	if ev.Status != Succeeded && ev.Status != Failed {
		return nil, apperr.Invalid("status must be succeeded or failed")
	}
	rows, err := tx.Query(ctx, `SELECT `+cols+` FROM payments WHERE provider_ref = $1 FOR UPDATE`, ev.ProviderRef)
	if err != nil {
		return nil, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Payment])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("payment with provider_ref", ev.ProviderRef)
	}
	if err != nil {
		return nil, err
	}
	if p.Status == ev.Status {
		return &p, nil
	}
	if p.Status != Pending {
		return nil, apperr.New(409, "payment_final", "payment %s is already %s", p.ID, p.Status)
	}
	if ev.Status == Succeeded {
		if ev.Amount != p.Amount || ev.Currency != p.Currency {
			// Book nothing; reconciliation will surface it for a human.
			return nil, apperr.New(422, "amount_mismatch", "provider reports %d %s, payment expects %d %s",
				ev.Amount, ev.Currency, p.Amount, p.Currency)
		}
		t, err := ledger.Post(ctx, tx, ledger.PostInput{
			Description: "Payment " + p.ID,
			Reference:   "payment:" + p.ID,
			Entries: []ledger.EntryInput{
				{AccountID: ClearingAccount(p.Currency), Direction: ledger.Debit, Amount: p.Amount},
				{AccountID: p.AccountID, Direction: ledger.Credit, Amount: p.Amount},
			},
		})
		if err != nil {
			return nil, err
		}
		p.TransactionID = &t.ID
	}
	err = tx.QueryRow(ctx, `UPDATE payments SET status = $2, transaction_id = $3, updated_at = now() WHERE id = $1 RETURNING updated_at`,
		p.ID, ev.Status, p.TransactionID).Scan(&p.UpdatedAt)
	if err != nil {
		return nil, err
	}
	p.Status = ev.Status
	return &p, webhook.Emit(ctx, tx, "payment."+ev.Status, p)
}
