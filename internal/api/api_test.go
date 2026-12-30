package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/EsDeathHere/neraca/internal/api"
	"github.com/EsDeathHere/neraca/internal/testdb"
	"github.com/EsDeathHere/neraca/internal/webhook"
)

func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }

const key = "test-api-key-0123456789"
const providerSecret = "provider-secret"

type client struct {
	t    *testing.T
	srv  *httptest.Server
	pool *pgxpool.Pool
}

func newClient(t *testing.T) *client {
	pool := testdb.New(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(api.New(pool, log, api.Config{APIKey: key, ProviderSecret: providerSecret, EnableSimulator: true}))
	t.Cleanup(srv.Close)
	return &client{t: t, srv: srv, pool: pool}
}

type resp struct {
	Status int
	Header http.Header
	Body   []byte
}

func (r resp) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Body, &m); err != nil {
		t.Fatalf("bad json %q: %v", r.Body, err)
	}
	return m
}

func (c *client) do(method, path string, body any, headers ...string) resp {
	c.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		j, _ := json.Marshal(b)
		rd = bytes.NewReader(j)
	}
	req, _ := http.NewRequest(method, c.srv.URL+path, rd)
	req.Header.Set("Authorization", "Bearer "+key)
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return resp{res.StatusCode, res.Header, b}
}

func (c *client) mustID(method, path string, body any) string {
	c.t.Helper()
	r := c.do(method, path, body)
	if r.Status >= 300 {
		c.t.Fatalf("%s %s: %d %s", method, path, r.Status, r.Body)
	}
	return r.json(c.t)["id"].(string)
}

func (c *client) wallet(name string) string {
	return c.mustID("POST", "/v1/accounts", map[string]any{"name": name, "currency": "IDR", "normal_balance": "credit"})
}

func (c *client) balance(id string) int64 {
	c.t.Helper()
	return int64(c.do("GET", "/v1/accounts/"+id, nil).json(c.t)["balance"].(float64))
}

// paidWallet creates a wallet and funds it through a settled payment.
func (c *client) paidWallet(amount int64) string {
	w := c.wallet("w")
	pay := c.mustID("POST", "/v1/payments", map[string]any{"account_id": w, "amount": amount})
	if r := c.do("POST", "/v1/sim/payments/"+pay+"/settle", map[string]any{"outcome": "succeeded"}); r.Status != 200 {
		c.t.Fatalf("settle: %d %s", r.Status, r.Body)
	}
	return w
}

func TestAuthRequired(t *testing.T) {
	c := newClient(t)
	req, _ := http.NewRequest("GET", c.srv.URL+"/v1/accounts", nil)
	req.Header.Set("Authorization", "Bearer wrong")
	res, _ := http.DefaultClient.Do(req)
	if res.StatusCode != 401 {
		t.Fatalf("got %d", res.StatusCode)
	}
}

func TestValidationErrors(t *testing.T) {
	c := newClient(t)
	cases := []struct {
		body any
		code int
	}{
		{"{not json", 400},
		{`{"name":"x","currency":"IDR","normal_balance":"credit","extra":1}`, 400},
		{map[string]any{"name": "x", "currency": "idr", "normal_balance": "credit"}, 422},
		{map[string]any{"name": "", "currency": "IDR", "normal_balance": "credit"}, 422},
	}
	for _, tc := range cases {
		if r := c.do("POST", "/v1/accounts", tc.body); r.Status != tc.code {
			t.Errorf("%v: got %d %s", tc.body, r.Status, r.Body)
		}
	}
}

func TestIdempotencyReplaysAndRejectsReuse(t *testing.T) {
	c := newClient(t)
	w := c.paidWallet(10_000)
	m := c.wallet("merchant")
	body := map[string]any{"from": w, "to": m, "amount": 1_000}

	first := c.do("POST", "/v1/transfers", body, "Idempotency-Key", "k1")
	second := c.do("POST", "/v1/transfers", body, "Idempotency-Key", "k1")
	if first.Status != 201 || second.Status != 201 || second.Header.Get("Idempotent-Replayed") != "true" {
		t.Fatalf("first %d, second %d replayed=%q", first.Status, second.Status, second.Header.Get("Idempotent-Replayed"))
	}
	if first.json(t)["id"] != second.json(t)["id"] {
		t.Fatal("replay returned a different transaction")
	}
	if c.balance(w) != 9_000 {
		t.Fatalf("balance %d, transfer applied twice", c.balance(w))
	}

	body["amount"] = 2_000
	if r := c.do("POST", "/v1/transfers", body, "Idempotency-Key", "k1"); r.Status != 422 {
		t.Fatalf("key reuse with different body: %d", r.Status)
	}
}

// The same request fired 20 times at once with one key moves money once.
func TestIdempotencyUnderConcurrency(t *testing.T) {
	c := newClient(t)
	w := c.paidWallet(10_000)
	m := c.wallet("merchant")
	body := map[string]any{"from": w, "to": m, "amount": 500}

	var wg sync.WaitGroup
	ids := make([]string, 20)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := c.do("POST", "/v1/transfers", body, "Idempotency-Key", "same")
			if r.Status != 201 {
				t.Errorf("status %d %s", r.Status, r.Body)
				return
			}
			var m map[string]any
			json.Unmarshal(r.Body, &m)
			ids[i], _ = m["id"].(string)
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if id != ids[0] {
			t.Fatalf("different results: %v", ids)
		}
	}
	if c.balance(w) != 9_500 {
		t.Fatalf("balance %d, want 9500", c.balance(w))
	}
}

// A failed request does not burn its key: fixing the problem and retrying
// with the same key works.
func TestIdempotencyKeyFreedAfterFailure(t *testing.T) {
	c := newClient(t)
	w := c.wallet("empty")
	m := c.wallet("merchant")
	body := map[string]any{"from": w, "to": m, "amount": 100}
	if r := c.do("POST", "/v1/transfers", body, "Idempotency-Key", "k"); r.Status != 422 {
		t.Fatalf("want insufficient funds, got %d", r.Status)
	}
	src := c.mustID("POST", "/v1/accounts", map[string]any{"name": "cash", "currency": "IDR", "normal_balance": "debit", "allow_negative": true})
	c.mustID("POST", "/v1/transactions", map[string]any{"entries": []map[string]any{
		{"account_id": src, "direction": "debit", "amount": 100},
		{"account_id": w, "direction": "credit", "amount": 100},
	}})
	if r := c.do("POST", "/v1/transfers", body, "Idempotency-Key", "k"); r.Status != 201 {
		t.Fatalf("retry after fix: %d %s", r.Status, r.Body)
	}
}

func TestProviderWebhookSignatureAndReplay(t *testing.T) {
	c := newClient(t)
	w := c.wallet("w")
	pay := c.do("POST", "/v1/payments", map[string]any{"account_id": w, "amount": 5_000}).json(t)
	ev, _ := json.Marshal(map[string]any{"provider_ref": pay["provider_ref"], "status": "succeeded", "amount": 5_000, "currency": "IDR"})

	post := func(sig string) int {
		req, _ := http.NewRequest("POST", c.srv.URL+"/provider/webhooks", bytes.NewReader(ev))
		req.Header.Set(webhook.SignatureHeader, sig)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := post(webhook.Sign("wrong", time.Now(), ev)); code != 401 {
		t.Fatalf("bad signature accepted: %d", code)
	}
	if code := post(webhook.Sign(providerSecret, time.Now().Add(-time.Hour), ev)); code != 401 {
		t.Fatalf("stale signature accepted: %d", code)
	}
	for range 3 { // providers deliver at least once
		if code := post(webhook.Sign(providerSecret, time.Now(), ev)); code != 200 {
			t.Fatalf("valid webhook: %d", code)
		}
	}
	if c.balance(w) != 5_000 {
		t.Fatalf("balance %d, want 5000 (booked exactly once)", c.balance(w))
	}
}

func TestReconciliationFindsAndFixesExceptions(t *testing.T) {
	c := newClient(t)
	w := c.wallet("w")
	newPay := func() string {
		return c.mustID("POST", "/v1/payments", map[string]any{"account_id": w, "amount": 1_000})
	}
	settle := func(id string, body map[string]any) {
		if r := c.do("POST", "/v1/sim/payments/"+id+"/settle", body); r.Status != 200 {
			t.Fatalf("settle %s: %d %s", id, r.Status, r.Body)
		}
	}
	ok, lost, short := newPay(), newPay(), newPay()
	settle(ok, map[string]any{"outcome": "succeeded"})
	settle(lost, map[string]any{"outcome": "succeeded", "drop_webhook": true})
	settle(short, map[string]any{"outcome": "succeeded", "settled_amount": 900})

	report := c.do("GET", "/v1/sim/settlement-report", nil)
	if report.Status != 200 {
		t.Fatalf("report: %d", report.Status)
	}
	run := c.do("POST", "/v1/reconciliations", string(report.Body)).json(t)
	if run["matched"].(float64) != 1 || run["mismatched"].(float64) != 2 {
		t.Fatalf("run: %v", run)
	}
	kinds := map[string]float64{}
	var lostItem float64
	for _, raw := range run["items"].([]any) {
		it := raw.(map[string]any)
		kinds[it["kind"].(string)]++
		if it["payment_id"] == lost {
			lostItem = it["id"].(float64)
		}
	}
	if kinds["matched"] != 1 || kinds["missing_in_ledger"] != 1 || kinds["amount_mismatch"] != 1 {
		t.Fatalf("kinds: %v", kinds)
	}

	if c.balance(w) != 2_000 {
		t.Fatalf("balance before resolve %d", c.balance(w))
	}
	// Resolving books the payment whose webhook was lost.
	if r := c.do("POST", fmt.Sprintf("/v1/reconciliation-items/%d/resolve", int64(lostItem)), nil); r.Status != 200 {
		t.Fatalf("resolve: %d %s", r.Status, r.Body)
	}
	if c.balance(w) != 3_000 {
		t.Fatalf("balance after resolve %d, want 3000", c.balance(w))
	}

	// A second run only reports what is still open.
	run2 := c.do("POST", "/v1/reconciliations", string(c.do("GET", "/v1/sim/settlement-report", nil).Body)).json(t)
	if run2["matched"].(float64) != 2 || run2["mismatched"].(float64) != 1 {
		t.Fatalf("second run: %v", run2)
	}
	if !c.do("GET", "/v1/integrity", nil).json(t)["ok"].(bool) {
		t.Fatal("ledger integrity check failed")
	}
}

func TestWebhookDeliveryRetriesThenSucceeds(t *testing.T) {
	c := newClient(t)
	var calls atomic.Int32
	var gotValid atomic.Bool
	var secret atomic.Value
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if calls.Add(1) < 3 {
			w.WriteHeader(503)
			return
		}
		gotValid.Store(webhook.Verify(secret.Load().(string), r.Header.Get(webhook.SignatureHeader), b, time.Minute, time.Now()) == nil)
	}))
	defer receiver.Close()

	ep := c.do("POST", "/v1/webhook-endpoints", map[string]any{"url": receiver.URL}).json(t)
	secret.Store(ep["secret"].(string))
	c.wallet("w") // no events
	c.paidWallet(100)

	d := &webhook.Dispatcher{Pool: c.pool, Client: webhook.SafeClient(true), Lease: time.Minute, Batch: 50,
		Backoff: func(int) time.Duration { return 0 }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	for range 5 {
		if _, err := d.RunOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	list := c.do("GET", "/v1/webhook-deliveries", nil).json(t)["data"].([]any)
	if len(list) == 0 {
		t.Fatal("no deliveries")
	}
	for _, raw := range list {
		if dl := raw.(map[string]any); dl["status"] != "succeeded" {
			t.Fatalf("delivery not delivered: %v", dl)
		}
	}
	if !gotValid.Load() {
		t.Fatal("receiver could not verify the signature")
	}
}

func TestSafeClientBlocksPrivateAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	if _, err := webhook.SafeClient(false).Get(srv.URL); err == nil || !strings.Contains(err.Error(), "non-public") {
		t.Fatalf("loopback not blocked: %v", err)
	}
}
