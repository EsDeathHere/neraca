-- Ledger -------------------------------------------------------------------

CREATE TABLE accounts (
    id             text PRIMARY KEY,
    name           text NOT NULL,
    currency       char(3) NOT NULL,
    normal_balance text NOT NULL CHECK (normal_balance IN ('debit', 'credit')),
    allow_negative boolean NOT NULL DEFAULT false,
    -- Cached balance in the account's normal direction. Always equal to the sum
    -- of its entries; kept here so posting can check funds without a SUM().
    balance        bigint NOT NULL DEFAULT 0,
    created_at     timestamptz NOT NULL DEFAULT now(),
    CHECK (allow_negative OR balance >= 0)
);

CREATE TABLE transactions (
    id          text PRIMARY KEY,
    description text NOT NULL DEFAULT '',
    reference   text CONSTRAINT transactions_reference_key UNIQUE,
    reversal_of text CONSTRAINT transactions_reversal_of_key UNIQUE REFERENCES transactions (id),
    created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE entries (
    id             bigserial PRIMARY KEY,
    transaction_id text NOT NULL REFERENCES transactions (id),
    account_id     text NOT NULL REFERENCES accounts (id),
    direction      text NOT NULL CHECK (direction IN ('debit', 'credit')),
    amount         bigint NOT NULL CHECK (amount > 0),
    currency       char(3) NOT NULL,
    balance_after  bigint NOT NULL
);
CREATE INDEX entries_account_idx ON entries (account_id, id);
CREATE INDEX entries_transaction_idx ON entries (transaction_id);

-- Double-entry invariant, enforced by the database at commit time:
-- per transaction and currency, debits equal credits.
CREATE FUNCTION check_transaction_balanced() RETURNS trigger AS $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM entries
        WHERE transaction_id = NEW.transaction_id
        GROUP BY currency
        HAVING sum(CASE WHEN direction = 'debit' THEN amount ELSE -amount END) <> 0
    ) THEN
        RAISE EXCEPTION 'transaction % is unbalanced', NEW.transaction_id;
    END IF;
    RETURN NULL;
END $$ LANGUAGE plpgsql;

CREATE CONSTRAINT TRIGGER entries_balanced
    AFTER INSERT ON entries DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION check_transaction_balanced();

-- History is append-only: mistakes are fixed with a reversal, never an edit.
CREATE FUNCTION forbid_change() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION '% is append-only', TG_TABLE_NAME;
END $$ LANGUAGE plpgsql;

CREATE TRIGGER entries_append_only BEFORE UPDATE OR DELETE ON entries
    FOR EACH ROW EXECUTE FUNCTION forbid_change();
CREATE TRIGGER transactions_append_only BEFORE UPDATE OR DELETE ON transactions
    FOR EACH ROW EXECUTE FUNCTION forbid_change();

-- Idempotency ----------------------------------------------------------------

CREATE TABLE idempotency_keys (
    key           text PRIMARY KEY,
    request_hash  text NOT NULL,
    status_code   int,
    response_body jsonb,
    created_at    timestamptz NOT NULL DEFAULT now()
);

-- Webhooks (transactional outbox) --------------------------------------------

CREATE TABLE webhook_endpoints (
    id         text PRIMARY KEY,
    url        text NOT NULL,
    secret     text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE events (
    id         text PRIMARY KEY,
    type       text NOT NULL,
    payload    jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE deliveries (
    id               bigserial PRIMARY KEY,
    event_id         text NOT NULL REFERENCES events (id),
    endpoint_id      text NOT NULL REFERENCES webhook_endpoints (id),
    status           text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'succeeded', 'dead')),
    attempts         int NOT NULL DEFAULT 0,
    next_attempt_at  timestamptz NOT NULL DEFAULT now(),
    last_status_code int,
    last_error       text,
    updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX deliveries_due_idx ON deliveries (next_attempt_at) WHERE status = 'pending';

-- Payments -------------------------------------------------------------------

CREATE TABLE payments (
    id             text PRIMARY KEY,
    account_id     text NOT NULL REFERENCES accounts (id),
    amount         bigint NOT NULL CHECK (amount > 0),
    currency       char(3) NOT NULL,
    status         text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'succeeded', 'failed')),
    provider_ref   text NOT NULL UNIQUE,
    transaction_id text REFERENCES transactions (id),
    reconciled_at  timestamptz,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    CHECK ((status = 'succeeded') = (transaction_id IS NOT NULL))
);

-- What the simulated payment provider believes happened. Lives here only so
-- the demo can produce a provider settlement report; a real provider keeps
-- this on their side.
CREATE TABLE sim_provider_payments (
    provider_ref text PRIMARY KEY,
    amount       bigint NOT NULL,
    currency     char(3) NOT NULL,
    status       text NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now()
);

-- Reconciliation -------------------------------------------------------------

CREATE TABLE reconciliation_runs (
    id         text PRIMARY KEY,
    rows       int NOT NULL,
    matched    int NOT NULL,
    mismatched int NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE reconciliation_items (
    id            bigserial PRIMARY KEY,
    run_id        text NOT NULL REFERENCES reconciliation_runs (id),
    kind          text NOT NULL CHECK (kind IN ('matched', 'missing_in_ledger', 'amount_mismatch', 'missing_in_report')),
    provider_ref  text NOT NULL,
    payment_id    text REFERENCES payments (id),
    report_amount bigint,
    ledger_amount bigint,
    currency      char(3) NOT NULL,
    resolved_at   timestamptz
);
CREATE INDEX reconciliation_items_run_idx ON reconciliation_items (run_id, id);
