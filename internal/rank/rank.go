// Package rank makes sort keys for manually ordered lists (fractional
// indexing): a new key can always be made between two others, so moving an
// item rewrites only that item's key. Keys compare as plain strings (byte
// order, SQLite's BINARY collation).
package rank

import (
	"fmt"
	"strings"
)

// digits in ascending byte order. A key never ends in the zero digit, so
// there is always room for a key before it.
const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// Between returns a key strictly between a and b. "" means no bound: use
// Between("", first) for a new first item and Between(last, "") for a new
// last one. a and b must be keys made by this package with a < b.
func Between(a, b string) (string, error) {
	if !valid(a) || !valid(b) {
		return "", fmt.Errorf("rank: invalid key %q or %q", a, b)
	}
	if b != "" && a >= b {
		return "", fmt.Errorf("rank: %q is not before %q", a, b)
	}
	return midpoint(a, b), nil
}

// Spread returns n keys in order, evenly spaced and as short as n allows,
// for giving a list whose keys grew long fresh ones.
func Spread(n int) []string {
	width, room := 1, len(digits)
	for room <= n {
		width++
		room *= len(digits)
	}
	keys := make([]string, n)
	buf := make([]byte, width)
	for i := range keys {
		v := (i + 1) * room / (n + 1)
		for j := width - 1; j >= 0; j-- {
			buf[j] = digits[v%len(digits)]
			v /= len(digits)
		}
		keys[i] = strings.TrimRight(string(buf), digits[:1])
	}
	return keys
}

func valid(k string) bool {
	if strings.HasSuffix(k, "0") {
		return false
	}
	for i := range len(k) {
		if strings.IndexByte(digits, k[i]) < 0 {
			return false
		}
	}
	return true
}

// midpoint follows the algorithm in David Greenspan's "Implementing
// Fractional Indexing": treat keys as base-62 fractions and take a short
// key between them.
func midpoint(a, b string) string {
	if b != "" {
		// Skip the common prefix, reading a as padded with zero digits.
		n := 0
		for n < len(b) {
			ca := digits[0]
			if n < len(a) {
				ca = a[n]
			}
			if ca != b[n] {
				break
			}
			n++
		}
		if n > 0 {
			rest := ""
			if n < len(a) {
				rest = a[n:]
			}
			return b[:n] + midpoint(rest, b[n:])
		}
	}
	da := 0
	if a != "" {
		da = strings.IndexByte(digits, a[0])
	}
	db := len(digits)
	if b != "" {
		db = strings.IndexByte(digits, b[0])
	}
	if db-da > 1 {
		return string(digits[(da+db+1)/2])
	}
	// The first digits are adjacent.
	if len(b) > 1 {
		return b[:1]
	}
	rest := ""
	if len(a) > 1 {
		rest = a[1:]
	}
	return string(digits[da]) + midpoint(rest, "")
}
