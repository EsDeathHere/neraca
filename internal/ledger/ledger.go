// Package ledger is a double-entry ledger: every transaction is a set of
// debit and credit entries that must balance per currency. History is
// append-only; corrections are made with reversals.
package ledger

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/EsDeathHere/neraca/internal/apperr"
	"github.com/EsDeathHere/neraca/internal/id"
	"github.com/EsDeathHere/neraca/internal/store"
	"github.com/EsDeathHere/neraca/internal/webhook"
)

const (
	Debit  = "debit"
	Credit = "credit"
)

var currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)

type Account struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Currency      string    `json:"currency"`
	NormalBalance string    `json:"normal_balance"`
	AllowNegative bool      `json:"allow_negative"`
	Balance       int64     `json:"balance"`
	CreatedAt     time.Time `json:"created_at"`
}

type Entry struct {
	ID            int64  `json:"id"`
	TransactionID string `json:"transaction_id"`
	AccountID     string `json:"account_id"`
	Direction     string `json:"direction"`
	Amount        int64  `json:"amount"`
	Currency      string `json:"currency"`
	BalanceAfter  int64  `json:"balance_after"`
}

type Transaction struct {
	ID          string    `json:"id"`
	Description string    `json:"description"`
	Reference   *string   `json:"reference"`
	ReversalOf  *string   `json:"reversal_of"`
	ReversedBy  *string   `json:"reversed_by"`
	CreatedAt   time.Time `json:"created_at"`
	Entries     []Entry   `json:"entries"`
}

type NewAccount struct {
	Name          string `json:"name"`
	Currency      string `json:"currency"`
	NormalBalance string `json:"normal_balance"`
	AllowNegative bool   `json:"allow_negative"`
}

type EntryInput struct {
	AccountID string `json:"account_id"`
	Direction string `json:"direction"`
	Amount    int64  `json:"amount"`
}

type PostInput struct {
	Description string       `json:"description"`
	Reference   string       `json:"reference"`
	Entries     []EntryInput `json:"entries"`
	reversalOf  string
}

const accountCols = `id, name, currency, normal_balance, allow_negative, balance, created_at`

func scanAccount(row pgx.Row) (*Account, error) {
	var a Account
	err := row.Scan(&a.ID, &a.Name, &a.Currency, &a.NormalBalance, &a.AllowNegative, &a.Balance, &a.CreatedAt)
	return &a, err
}

func CreateAccount(ctx context.Context, db store.DB, in NewAccount) (*Account, error) {
	if in.Name == "" || len(in.Name) > 200 {
		return nil, apperr.Invalid("name is required and at most 200 characters")
	}
	if !currencyRe.MatchString(in.Currency) {
		return nil, apperr.Invalid("currency must be a 3-letter uppercase ISO 4217 code")
	}
	if in.NormalBalance != Debit && in.NormalBalance != Credit {
		return nil, apperr.Invalid("normal_balance must be debit or credit")
	}
	return scanAccount(db.QueryRow(ctx,
		`INSERT INTO accounts (id, name, currency, normal_balance, allow_negative)
		 VALUES ($1, $2, $3, $4, $5) RETURNING `+accountCols,
		id.New("acct"), in.Name, in.Currency, in.NormalBalance, in.AllowNegative))
}

// EnsureSystemAccount creates an account with a fixed id if it does not exist.
func EnsureSystemAccount(ctx context.Context, db store.DB, accountID, name, currency, normal string) error {
	_, err := db.Exec(ctx,
		`INSERT INTO accounts (id, name, currency, normal_balance, allow_negative)
		 VALUES ($1, $2, $3, $4, false) ON CONFLICT (id) DO NOTHING`,
		accountID, name, currency, normal)
	return err
}

func GetAccount(ctx context.Context, db store.DB, accountID string) (*Account, error) {
	a, err := scanAccount(db.QueryRow(ctx, `SELECT `+accountCols+` FROM accounts WHERE id = $1`, accountID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("account", accountID)
	}
	return a, err
}

func ListAccounts(ctx context.Context, db store.DB) ([]Account, error) {
	// shortcut: no pagination, fine for hundreds of accounts; add a cursor like ListTransactions past that.
	rows, err := db.Query(ctx, `SELECT `+accountCols+` FROM accounts ORDER BY created_at, id LIMIT 1000`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Account, error) {
		a, err := scanAccount(r)
		return *a, err
	})
}

// signed turns an entry into its effect on an account's balance.
func signed(normal, direction string, amount int64) int64 {
	if normal == direction {
		return amount
	}
	return -amount
}

// Post records a balanced transaction inside tx. Accounts are locked in id
// order so concurrent transactions touching the same accounts cannot deadlock.
func Post(ctx context.Context, tx pgx.Tx, in PostInput) (*Transaction, error) {
	if len(in.Entries) < 2 || len(in.Entries) > 100 {
		return nil, apperr.Invalid("a transaction needs between 2 and 100 entries")
	}
	if len(in.Description) > 500 || len(in.Reference) > 200 {
		return nil, apperr.Invalid("description is limited to 500 and reference to 200 characters")
	}
	ids := make([]string, 0, len(in.Entries))
	seen := map[string]bool{}
	for i, e := range in.Entries {
		if e.AccountID == "" {
			return nil, apperr.Invalid("entries[%d].account_id is required", i)
		}
		if e.Direction != Debit && e.Direction != Credit {
			return nil, apperr.Invalid("entries[%d].direction must be debit or credit", i)
		}
		if e.Amount <= 0 {
			return nil, apperr.Invalid("entries[%d].amount must be a positive integer in minor units", i)
		}
		if !seen[e.AccountID] {
			seen[e.AccountID] = true
			ids = append(ids, e.AccountID)
		}
	}
	sort.Strings(ids)

	rows, err := tx.Query(ctx, `SELECT `+accountCols+` FROM accounts WHERE id = ANY($1) ORDER BY id FOR UPDATE`, ids)
	if err != nil {
		return nil, err
	}
	accts, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Account, error) { return scanAccount(r) })
	if err != nil {
		return nil, err
	}
	byID := make(map[string]*Account, len(accts))
	for _, a := range accts {
		byID[a.ID] = a
	}
	for _, accountID := range ids {
		if byID[accountID] == nil {
			return nil, apperr.NotFound("account", accountID)
		}
	}

	// Balance check per currency; amounts are capped so the sums cannot overflow.
	net := map[string]int64{}
	for i, e := range in.Entries {
		if e.Amount > 1e15 {
			return nil, apperr.Invalid("entries[%d].amount is too large", i)
		}
		net[byID[e.AccountID].Currency] += signed(Debit, e.Direction, e.Amount)
	}
	for cur, n := range net {
		if n != 0 {
			return nil, apperr.New(422, "unbalanced", "debits and credits in %s differ by %d", cur, n)
		}
	}

	t := Transaction{ID: id.New("txn"), Description: in.Description}
	if in.Reference != "" {
		t.Reference = &in.Reference
	}
	if in.reversalOf != "" {
		t.ReversalOf = &in.reversalOf
	}
	err = tx.QueryRow(ctx,
		`INSERT INTO transactions (id, description, reference, reversal_of) VALUES ($1, $2, $3, $4) RETURNING created_at`,
		t.ID, t.Description, t.Reference, t.ReversalOf).Scan(&t.CreatedAt)
	switch {
	case store.IsUniqueViolation(err, "transactions_reference_key"):
		return nil, apperr.New(409, "duplicate_reference", "a transaction with reference %q already exists", in.Reference)
	case store.IsUniqueViolation(err, "transactions_reversal_of_key"):
		return nil, apperr.New(409, "already_reversed", "transaction %s has already been reversed", in.reversalOf)
	case err != nil:
		return nil, err
	}

	for _, e := range in.Entries {
		a := byID[e.AccountID]
		a.Balance += signed(a.NormalBalance, e.Direction, e.Amount)
		ent := Entry{TransactionID: t.ID, AccountID: a.ID, Direction: e.Direction, Amount: e.Amount, Currency: a.Currency, BalanceAfter: a.Balance}
		if err := tx.QueryRow(ctx,
			`INSERT INTO entries (transaction_id, account_id, direction, amount, currency, balance_after)
			 VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
			ent.TransactionID, ent.AccountID, ent.Direction, ent.Amount, ent.Currency, ent.BalanceAfter).Scan(&ent.ID); err != nil {
			return nil, err
		}
		t.Entries = append(t.Entries, ent)
	}
	for _, accountID := range ids {
		a := byID[accountID]
		if a.Balance < 0 && !a.AllowNegative {
			return nil, apperr.New(422, "insufficient_funds", "account %s would go to %d %s", a.ID, a.Balance, a.Currency)
		}
		if _, err := tx.Exec(ctx, `UPDATE accounts SET balance = $2 WHERE id = $1`, a.ID, a.Balance); err != nil {
			return nil, err
		}
	}
	if err := webhook.Emit(ctx, tx, "transaction.posted", t); err != nil {
		return nil, err
	}
	return &t, nil
}

// Transfer moves amount from one account to another: it debits from and
// credits to. For credit-normal accounts (customer wallets) that lowers the
// source balance and raises the destination balance.
func Transfer(ctx context.Context, tx pgx.Tx, from, to string, amount int64, description, reference string) (*Transaction, error) {
	if from == to {
		return nil, apperr.Invalid("from and to must be different accounts")
	}
	return Post(ctx, tx, PostInput{Description: description, Reference: reference, Entries: []EntryInput{
		{AccountID: from, Direction: Debit, Amount: amount},
		{AccountID: to, Direction: Credit, Amount: amount},
	}})
}

// Reverse posts a new transaction with every entry of the original flipped.
func Reverse(ctx context.Context, tx pgx.Tx, txnID string) (*Transaction, error) {
	orig, err := GetTransaction(ctx, tx, txnID)
	if err != nil {
		return nil, err
	}
	if orig.ReversalOf != nil {
		return nil, apperr.New(422, "not_reversible", "transaction %s is itself a reversal", txnID)
	}
	in := PostInput{Description: "Reversal of " + txnID, reversalOf: txnID}
	for _, e := range orig.Entries {
		dir := Debit
		if e.Direction == Debit {
			dir = Credit
		}
		in.Entries = append(in.Entries, EntryInput{AccountID: e.AccountID, Direction: dir, Amount: e.Amount})
	}
	return Post(ctx, tx, in)
}

const txnCols = `t.id, t.description, t.reference, t.reversal_of, r.id, t.created_at`
const txnFrom = ` FROM transactions t LEFT JOIN transactions r ON r.reversal_of = t.id`

func GetTransaction(ctx context.Context, db store.DB, txnID string) (*Transaction, error) {
	var t Transaction
	err := db.QueryRow(ctx, `SELECT `+txnCols+txnFrom+` WHERE t.id = $1`, txnID).
		Scan(&t.ID, &t.Description, &t.Reference, &t.ReversalOf, &t.ReversedBy, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("transaction", txnID)
	}
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, `SELECT id, transaction_id, account_id, direction, amount, currency, balance_after
		FROM entries WHERE transaction_id = $1 ORDER BY id`, txnID)
	if err != nil {
		return nil, err
	}
	t.Entries, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Entry])
	return &t, err
}

// ListTransactions returns newest first. before is an exclusive transaction
// id cursor; ids sort by creation time.
func ListTransactions(ctx context.Context, db store.DB, before string, limit int) ([]Transaction, error) {
	rows, err := db.Query(ctx, `SELECT `+txnCols+txnFrom+`
		WHERE ($1 = '' OR t.id < $1) ORDER BY t.id DESC LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Transaction, error) {
		var t Transaction
		err := r.Scan(&t.ID, &t.Description, &t.Reference, &t.ReversalOf, &t.ReversedBy, &t.CreatedAt)
		return t, err
	})
	if err != nil || len(list) == 0 {
		return list, err
	}
	idx := map[string]int{}
	ids := make([]string, len(list))
	for i, t := range list {
		idx[t.ID] = i
		ids[i] = t.ID
		list[i].Entries = []Entry{}
	}
	rows, err = db.Query(ctx, `SELECT id, transaction_id, account_id, direction, amount, currency, balance_after
		FROM entries WHERE transaction_id = ANY($1) ORDER BY id`, ids)
	if err != nil {
		return nil, err
	}
	ents, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Entry])
	for _, e := range ents {
		list[idx[e.TransactionID]].Entries = append(list[idx[e.TransactionID]].Entries, e)
	}
	return list, err
}

type AccountEntry struct {
	Entry
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"created_at"`
}

// ListAccountEntries returns an account statement, newest first. before is an
// exclusive entry id cursor (0 = from the newest).
func ListAccountEntries(ctx context.Context, db store.DB, accountID string, before int64, limit int) ([]AccountEntry, error) {
	if _, err := GetAccount(ctx, db, accountID); err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, `SELECT e.id, e.transaction_id, e.account_id, e.direction, e.amount, e.currency, e.balance_after,
		t.description, t.created_at
		FROM entries e JOIN transactions t ON t.id = e.transaction_id
		WHERE e.account_id = $1 AND ($2 = 0 OR e.id < $2) ORDER BY e.id DESC LIMIT $3`, accountID, before, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (AccountEntry, error) {
		var e AccountEntry
		err := r.Scan(&e.ID, &e.TransactionID, &e.AccountID, &e.Direction, &e.Amount, &e.Currency, &e.BalanceAfter, &e.Description, &e.CreatedAt)
		return e, err
	})
}

type AccountDrift struct {
	AccountID     string `json:"account_id"`
	CachedBalance int64  `json:"cached_balance"`
	EntrySum      int64  `json:"entry_sum"`
}

type CurrencyTotal struct {
	Currency string `json:"currency"`
	Debits   int64  `json:"debits"`
	Credits  int64  `json:"credits"`
}

type Integrity struct {
	OK         bool            `json:"ok"`
	Drift      []AccountDrift  `json:"drift"`
	Currencies []CurrencyTotal `json:"currencies"`
	CheckedAt  time.Time       `json:"checked_at"`
}

// CheckIntegrity recomputes every balance from its entries and the trial
// balance per currency. On a healthy ledger Drift is empty and debits equal
// credits for every currency.
func CheckIntegrity(ctx context.Context, db store.DB) (*Integrity, error) {
	out := Integrity{OK: true, Drift: []AccountDrift{}, Currencies: []CurrencyTotal{}, CheckedAt: time.Now().UTC()}
	rows, err := db.Query(ctx, `SELECT a.id, a.balance, s.total FROM accounts a
		CROSS JOIN LATERAL (SELECT COALESCE(sum(CASE WHEN e.direction = a.normal_balance THEN e.amount ELSE -e.amount END), 0)::bigint AS total
		                    FROM entries e WHERE e.account_id = a.id) s
		WHERE a.balance <> s.total ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	if out.Drift, err = pgx.CollectRows(rows, pgx.RowToStructByPos[AccountDrift]); err != nil {
		return nil, err
	}
	rows, err = db.Query(ctx, `SELECT currency::text,
		COALESCE(sum(amount) FILTER (WHERE direction = 'debit'), 0)::bigint,
		COALESCE(sum(amount) FILTER (WHERE direction = 'credit'), 0)::bigint
		FROM entries GROUP BY currency ORDER BY currency`)
	if err != nil {
		return nil, err
	}
	if out.Currencies, err = pgx.CollectRows(rows, pgx.RowToStructByPos[CurrencyTotal]); err != nil {
		return nil, err
	}
	if out.Drift == nil {
		out.Drift = []AccountDrift{}
	}
	if out.Currencies == nil {
		out.Currencies = []CurrencyTotal{}
	}
	out.OK = len(out.Drift) == 0
	for _, c := range out.Currencies {
		if c.Debits != c.Credits {
			out.OK = false
		}
	}
	return &out, nil
}
