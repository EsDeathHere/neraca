package webhook

import (
	"testing"
	"time"
)

func TestSignVerify(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	body := []byte(`{"id":"evt_1"}`)
	sig := Sign("s3cret", now, body)
	if err := Verify("s3cret", sig, body, time.Minute, now.Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}
	for name, err := range map[string]error{
		"wrong secret":  Verify("other", sig, body, time.Minute, now),
		"tampered body": Verify("s3cret", sig, []byte(`{"id":"evt_2"}`), time.Minute, now),
		"too old":       Verify("s3cret", sig, body, time.Minute, now.Add(2*time.Minute)),
		"garbage":       Verify("s3cret", "nope", body, time.Minute, now),
	} {
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDefaultBackoffGrowsAndCaps(t *testing.T) {
	if d := DefaultBackoff(1); d < 8*time.Second || d > 12*time.Second {
		t.Fatalf("first backoff %v", d)
	}
	if d := DefaultBackoff(50); d > 6*time.Hour*12/10 {
		t.Fatalf("cap exceeded: %v", d)
	}
}
