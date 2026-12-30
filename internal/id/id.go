// Package id generates prefixed, time-sortable identifiers (ULID layout).
package id

import (
	"crypto/rand"
	"encoding/binary"
	"math/big"
	"time"
)

const alphabet = "0123456789abcdefghjkmnpqrstvwxyz" // Crockford base32, lowercase

// New returns "<prefix>_" followed by 26 characters: 48 bits of Unix milliseconds
// and 80 random bits. Sorting ids as strings sorts them by creation time
// (ids created in the same millisecond have no defined order).
func New(prefix string) string {
	var b [16]byte
	var ms [8]byte
	binary.BigEndian.PutUint64(ms[:], uint64(time.Now().UnixMilli()))
	copy(b[:6], ms[2:])
	if _, err := rand.Read(b[6:]); err != nil {
		panic(err) // crypto/rand never fails on supported platforms
	}
	n := new(big.Int).SetBytes(b[:])
	mod := big.NewInt(32)
	r := new(big.Int)
	out := make([]byte, 26)
	for i := 25; i >= 0; i-- {
		n.DivMod(n, mod, r)
		out[i] = alphabet[r.Int64()]
	}
	return prefix + "_" + string(out)
}
