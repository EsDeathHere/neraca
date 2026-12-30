# Neraca

A double-entry ledger and payment engine in Go and PostgreSQL, with a React console for the people who operate it.

*Neraca* is Indonesian for "balance sheet". The service records money movement the way accounting does: every transaction is a set of debits and credits that must balance, history is append-only, and mistakes are corrected with reversals. Around the ledger it implements the parts that payment systems get wrong most often: idempotent writes, webhook delivery with retries, and reconciliation against the payment provider's settlement report.

## What it does

| Area | Behavior |
|---|---|
| Ledger | Accounts with a normal balance (debit or credit). Transactions with 2 to 100 entries, balanced per currency. Overdraft blocked unless the account allows it. Reversals post a mirrored transaction; a transaction can be reversed once. |
| Database invariants | A deferred constraint trigger rejects any unbalanced transaction at commit, and triggers make `entries` and `transactions` append-only. Application bugs cannot write unbalanced or edited history. |
| Concurrency | Accounts are locked with `SELECT ... FOR UPDATE` in id order, so concurrent transfers neither overdraw nor deadlock. |
| Idempotency | Every write accepts an `Idempotency-Key`. The key, the change and the saved response commit in one transaction, so retries and concurrent duplicates apply once and get the original response. Reusing a key for a different request is rejected. |
| Payments | Payments start pending and are booked only when the provider confirms them through a signed webhook. Duplicate provider webhooks are no-ops; contradicting ones are rejected. |
| Outgoing webhooks | Transactional outbox: events are written in the same transaction as the change. A dispatcher claims due deliveries with `FOR UPDATE SKIP LOCKED` and a lease (safe with many workers), signs them with HMAC-SHA256 over a timestamp and the body, and retries with capped, jittered exponential backoff for 8 attempts before marking them dead. Connections to private and loopback addresses are refused at dial time (SSRF). |
| Reconciliation | Upload the provider's settlement CSV. Each row is matched against the ledger and classified as matched, missing in ledger, amount mismatch, or missing in report. A payment whose webhook was lost can be booked from the report in one click. |
| Integrity check | Recomputes every account balance from its entries and the trial balance per currency. |
| Provider simulator | A stand-in payment provider (`NERACA_SIMULATOR=on`) that can settle normally, decline, lose its webhook, or settle a different amount, so every failure path can be demonstrated locally. |

## Architecture

```mermaid
flowchart LR
  client["API client / console"] -->|"Bearer key + Idempotency-Key"| api["HTTP API (net/http)"]
  provider["Payment provider"] -->|"signed webhook"| api
  api --> pg[("PostgreSQL")]
  pg -->|"outbox: deliveries"| disp["Webhook dispatcher"]
  disp -->|"HMAC-signed POST, retries"| receivers["Your services"]
  report["Settlement report CSV"] --> api
```

One Go binary runs the API and the dispatcher. PostgreSQL is the only dependency; it holds the ledger, the idempotency keys and the outbox, which is what makes the "write + event" and "write + stored response" pairs atomic.

```
cmd/neraca          server entry point
cmd/devdb           local PostgreSQL without Docker
internal/ledger     accounts, posting, reversals, integrity check
internal/payments   payment lifecycle, provider events, simulator
internal/recon      settlement report parsing and matching
internal/webhook    outbox, dispatcher, signing, SSRF-safe client
internal/api        HTTP handlers, idempotency, auth
internal/store      connection pool, embedded SQL migrations
web/                React + TypeScript console
```

## Run it

With Docker:

```sh
docker compose up --build
# open http://localhost:8080 and use the key dev-key-change-me-please
```

Without Docker (Go 1.27+, Node 22+):

```sh
go run ./cmd/devdb &        # PostgreSQL on :5433, data in .devdb/
(cd web && npm ci && npm run build)
DATABASE_URL='postgres://postgres:postgres@localhost:5433/neraca?sslmode=disable' \
NERACA_API_KEY=dev-key-change-me-please NERACA_PROVIDER_SECRET=dev-provider-secret \
NERACA_SIMULATOR=on NERACA_WEB_DIR=web/dist go run ./cmd/neraca
```

For dashboard development, run `npm run dev` in `web/`; Vite proxies `/v1` to `:8080`.

### Configuration

| Variable | Meaning |
|---|---|
| `DATABASE_URL` | PostgreSQL connection string (required) |
| `NERACA_API_KEY` | Bearer key for `/v1/*`, at least 16 characters (required) |
| `NERACA_PROVIDER_SECRET` | Secret that verifies `POST /provider/webhooks` |
| `NERACA_SIMULATOR` | `on` exposes `/v1/sim/*` |
| `NERACA_WEB_DIR` | Directory of the built console to serve at `/` |
| `NERACA_DISPATCHER` | `off` disables the webhook dispatcher in this process |
| `NERACA_WEBHOOK_ALLOW_PRIVATE` | `true` allows webhook URLs on private networks (local testing only) |
| `PORT` | Listen port, default 8080 |

## A tour with curl

```sh
K='Authorization: Bearer dev-key-change-me-please'
API=http://localhost:8080/v1

# A customer wallet (credit-normal: money we owe the customer)
W=$(curl -s -H "$K" $API/accounts -d '{"name":"Wallet: Sari","currency":"IDR","normal_balance":"credit"}' | jq -r .id)

# Collect a payment and let the simulated provider settle it
P=$(curl -s -H "$K" $API/payments -d "{\"account_id\":\"$W\",\"amount\":150000}" | jq -r .id)
curl -s -H "$K" $API/sim/payments/$P/settle -d '{"outcome":"succeeded"}'

# Run the same transfer twice with one key: it is applied once
M=$(curl -s -H "$K" $API/accounts -d '{"name":"Merchant","currency":"IDR","normal_balance":"credit"}' | jq -r .id)
for i in 1 2; do
  curl -si -H "$K" -H 'Idempotency-Key: order-42' $API/transfers -d "{\"from\":\"$W\",\"to\":\"$M\",\"amount\":40000}" | grep -i -e '^HTTP' -e replayed
done

# Reconcile against the provider's report
curl -s -H "$K" $API/sim/settlement-report | curl -s -H "$K" -H 'Content-Type: text/csv' --data-binary @- $API/reconciliations | jq '{matched, mismatched}'

curl -s -H "$K" $API/integrity | jq .ok
```

Amounts are integers in the currency's smallest unit used by the API (whole rupiah for IDR, cents for USD). Floating point never touches money.

## Receiving Neraca webhooks

Each delivery has a `Neraca-Signature: t=<unix seconds>,v1=<hex>` header, where `v1` is HMAC-SHA256 of `"<t>.<raw body>"` keyed with the endpoint secret shown once at creation. Verify the raw body before parsing it and reject timestamps older than a few minutes. `webhook.Verify` in `internal/webhook` is a reference implementation. Deliveries are at least once; deduplicate on the event `id`.

## Tests

```sh
go test -race ./...          # starts an embedded PostgreSQL, or uses TEST_DATABASE_URL
cd web && npm test
```

The Go tests run against a real PostgreSQL, one fresh database per test. They cover:

- 50 concurrent withdrawals against one wallet: exactly the ones that fit succeed and the balance never goes negative
- transfers in opposite directions between two accounts finish without deadlocks
- raw SQL that skips the application still cannot commit an unbalanced transaction or edit history
- one request fired 20 times at once with the same idempotency key moves money once
- a failed request frees its idempotency key; a key reused with a different body is rejected
- provider webhooks with a bad or stale signature are refused; valid duplicates book once
- reconciliation finds a lost webhook and a short settlement, and resolving books the lost payment
- outgoing webhooks retry through 503s, then arrive with a signature the receiver can verify
- the webhook client refuses loopback addresses

## Design decisions

- **Cached balances plus entries.** Each account stores its balance so posting can check funds under a row lock without summing history. The integrity check proves the cache matches the entries.
- **Database-enforced invariants.** Balance and append-only rules live in PostgreSQL triggers as well as in Go, because the database is the last line of defense against bugs and manual SQL.
- **No ORM, no framework.** `net/http` routing and `pgx` with plain SQL keep locking and transaction boundaries visible in the code, which is where correctness in a ledger is decided.
- **Outbox over publish-after-commit.** Publishing to a queue after committing can lose events on a crash. Writing the event in the same transaction cannot.

## Not built yet

- One API key for everything; no per-user roles or audit of who did what.
- Cross-currency transfers (would need FX accounts and rates).
- The account list and the reconciliation loader are unpaginated (see the `shortcut:` comments for limits).
- Only the simulated payment provider is wired in.
