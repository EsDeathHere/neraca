package ledger_test

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/EsDeathHere/neraca/internal/apperr"
	"github.com/EsDeathHere/neraca/internal/ledger"
	"github.com/EsDeathHere/neraca/internal/testdb"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

var ctx = context.Background()

func account(t *testing.T, pool *pgxpool.Pool, name, normal string, allowNeg bool) string {
	t.Helper()
	a, err := ledger.CreateAccount(ctx, pool, ledger.NewAccount{Name: name, Currency: "IDR", NormalBalance: normal, AllowNegative: allowNeg})
	if err != nil {
		t.Fatal(err)
	}
	return a.ID
}

func inTx[T any](pool *pgxpool.Pool, fn func(pgx.Tx) (T, error)) (T, error) {
	var out T
	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error
		out, err = fn(tx)
		return err
	})
	return out, err
}

func code(err error) string {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code
	}
	return ""
}

func balance(t *testing.T, pool *pgxpool.Pool, id string) int64 {
	t.Helper()
	a, err := ledger.GetAccount(ctx, pool, id)
	if err != nil {
		t.Fatal(err)
	}
	return a.Balance
}

// fund gives a wallet money from a source account that may go negative.
func fund(t *testing.T, pool *pgxpool.Pool, wallet string, amount int64) {
	t.Helper()
	src := account(t, pool, "source", ledger.Debit, true)
	if _, err := inTx(pool, func(tx pgx.Tx) (*ledger.Transaction, error) {
		return ledger.Post(ctx, tx, ledger.PostInput{Entries: []ledger.EntryInput{
			{AccountID: src, Direction: ledger.Debit, Amount: amount},
			{AccountID: wallet, Direction: ledger.Credit, Amount: amount},
		}})
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPostAndReverse(t *testing.T) {
	pool := testdb.New(t)
	a := account(t, pool, "alice", ledger.Credit, false)
	b := account(t, pool, "bob", ledger.Credit, false)
	fund(t, pool, a, 10_000)

	txn, err := inTx(pool, func(tx pgx.Tx) (*ledger.Transaction, error) {
		return ledger.Transfer(ctx, tx, a, b, 2_500, "rent", "")
	})
	if err != nil {
		t.Fatal(err)
	}
	if balance(t, pool, a) != 7_500 || balance(t, pool, b) != 2_500 {
		t.Fatalf("balances after transfer: %d %d", balance(t, pool, a), balance(t, pool, b))
	}

	if _, err := inTx(pool, func(tx pgx.Tx) (*ledger.Transaction, error) { return ledger.Reverse(ctx, tx, txn.ID) }); err != nil {
		t.Fatal(err)
	}
	if balance(t, pool, a) != 10_000 || balance(t, pool, b) != 0 {
		t.Fatalf("balances after reversal: %d %d", balance(t, pool, a), balance(t, pool, b))
	}
	_, err = inTx(pool, func(tx pgx.Tx) (*ledger.Transaction, error) { return ledger.Reverse(ctx, tx, txn.ID) })
	if code(err) != "already_reversed" {
		t.Fatalf("second reversal: want already_reversed, got %v", err)
	}
	got, _ := ledger.GetTransaction(ctx, pool, txn.ID)
	if got.ReversedBy == nil {
		t.Fatal("reversed_by not set")
	}
}

func TestRejects(t *testing.T) {
	pool := testdb.New(t)
	a := account(t, pool, "alice", ledger.Credit, false)
	b := account(t, pool, "bob", ledger.Credit, false)
	fund(t, pool, a, 100)

	cases := map[string]ledger.PostInput{
		"unbalanced":         {Entries: []ledger.EntryInput{{a, ledger.Debit, 50}, {b, ledger.Credit, 40}}},
		"insufficient_funds": {Entries: []ledger.EntryInput{{a, ledger.Debit, 101}, {b, ledger.Credit, 101}}},
		"validation_error":   {Entries: []ledger.EntryInput{{a, ledger.Debit, 0}, {b, ledger.Credit, 0}}},
		"not_found":          {Entries: []ledger.EntryInput{{a, ledger.Debit, 1}, {"acct_nope", ledger.Credit, 1}}},
	}
	for want, in := range cases {
		_, err := inTx(pool, func(tx pgx.Tx) (*ledger.Transaction, error) { return ledger.Post(ctx, tx, in) })
		if code(err) != want {
			t.Errorf("%s: got %v", want, err)
		}
	}
	if balance(t, pool, a) != 100 {
		t.Fatal("a rejected transaction changed a balance")
	}
}

// The database itself refuses unbalanced or edited history, even if
// application code is bypassed.
func TestDatabaseInvariants(t *testing.T) {
	pool := testdb.New(t)
	a := account(t, pool, "alice", ledger.Credit, true)

	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO transactions (id) VALUES ('txn_raw')`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO entries (transaction_id, account_id, direction, amount, currency, balance_after)
			VALUES ('txn_raw', $1, 'debit', 5, 'IDR', -5)`, a)
		return err
	})
	if err == nil {
		t.Fatal("unbalanced raw insert committed")
	}

	fund(t, pool, a, 10)
	if _, err := pool.Exec(ctx, `UPDATE entries SET amount = 1`); err == nil {
		t.Fatal("entries were editable")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM transactions`); err == nil {
		t.Fatal("transactions were deletable")
	}
}

// 50 concurrent withdrawals of 30 from a wallet holding 1000: exactly 33 fit.
// Without row locks several would read the same balance and overdraw it.
func TestConcurrentTransfersNeverOverdraw(t *testing.T) {
	pool := testdb.New(t)
	src := account(t, pool, "wallet", ledger.Credit, false)
	dst := account(t, pool, "merchant", ledger.Credit, false)
	fund(t, pool, src, 1_000)

	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, insufficient := 0, 0
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := inTx(pool, func(tx pgx.Tx) (*ledger.Transaction, error) {
				return ledger.Transfer(ctx, tx, src, dst, 30, "", "")
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case code(err) == "insufficient_funds":
				insufficient++
			default:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if ok != 33 || insufficient != 17 {
		t.Fatalf("ok=%d insufficient=%d, want 33/17", ok, insufficient)
	}
	if b := balance(t, pool, src); b != 10 {
		t.Fatalf("wallet balance %d, want 10", b)
	}
	chk, err := ledger.CheckIntegrity(ctx, pool)
	if err != nil || !chk.OK {
		t.Fatalf("integrity: %+v %v", chk, err)
	}
}

// Transfers in opposite directions lock the same two rows; ordered locking
// means none of them fails with a deadlock.
func TestOpposingTransfersDoNotDeadlock(t *testing.T) {
	pool := testdb.New(t)
	a := account(t, pool, "a", ledger.Credit, false)
	b := account(t, pool, "b", ledger.Credit, false)
	fund(t, pool, a, 1_000_000)
	fund(t, pool, b, 1_000_000)

	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			from, to := a, b
			if i%2 == 1 {
				from, to = b, a
			}
			if _, err := inTx(pool, func(tx pgx.Tx) (*ledger.Transaction, error) {
				return ledger.Transfer(ctx, tx, from, to, 7, "", "")
			}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if balance(t, pool, a) != 1_000_000 || balance(t, pool, b) != 1_000_000 {
		t.Fatalf("balances drifted: %d %d", balance(t, pool, a), balance(t, pool, b))
	}
}
