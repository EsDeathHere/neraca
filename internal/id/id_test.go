package id

import (
	"strings"
	"testing"
	"time"
)

func TestNewIsPrefixedAndSortable(t *testing.T) {
	a := New("txn")
	time.Sleep(2 * time.Millisecond)
	b := New("txn")
	if !strings.HasPrefix(a, "txn_") || len(a) != 30 {
		t.Fatalf("bad id %q", a)
	}
	if a >= b {
		t.Fatalf("ids not time-ordered: %s >= %s", a, b)
	}
}
