// Package pid turns row IDs into the opaque IDs that pages, forms and
// remote MCP show, and back.
//
// Rows keep their sequential integer keys inside the app. Outside, an ID
// that counted up would say how many rows every user had made and when
// (adding two things an hour apart shows how many others added in
// between). So IDs leave through a keyed permutation of the 64-bit space,
// a four-round Feistel network keyed from the database (app_secrets), and
// come back through its inverse. Encoded they are always 13 lowercase
// base32 characters, so a raw integer that slips into a page is refused
// rather than read as some other row.
//
// This only hides the counter. Every lookup still checks the row is the
// user's.
package pid

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
)

const Len = 13

const rounds byte = 4

var enc = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

type Codec struct {
	key [32]byte
}

// New returns a codec for key, which must be at least 32 random bytes.
func New(key []byte) (*Codec, error) {
	if len(key) < 32 {
		return nil, fmt.Errorf("pid: key is %d bytes, want at least 32", len(key))
	}
	return &Codec{key: sha256.Sum256(key)}, nil
}

// Load reads the key the migrations created and returns its codec.
func Load(ctx context.Context, db *sql.DB) (*Codec, error) {
	var key []byte
	err := db.QueryRowContext(ctx, `SELECT value FROM app_secrets WHERE name = 'pid'`).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("pid: no key in app_secrets (database not migrated?)")
	}
	if err != nil {
		return nil, err
	}
	return New(key)
}

// round is the Feistel round function: SHA-256 of the key, the round and
// the half, cut to 32 bits. Inputs have a fixed length, so prefixing the
// key is a sound PRF here.
func (c *Codec) round(i byte, half uint32) uint32 {
	var in [32 + 1 + 4]byte
	copy(in[:], c.key[:])
	in[32] = i
	binary.BigEndian.PutUint32(in[33:], half)
	sum := sha256.Sum256(in[:])
	return binary.BigEndian.Uint32(sum[:4])
}

// Token is what only this app can make for a user and a purpose, to know a
// link of its own when it comes back from outside.
func (c *Codec) Token(purpose string, userID int64) string {
	mac := hmac.New(sha256.New, c.key[:])
	fmt.Fprintf(mac, "%s:%d", purpose, userID)
	return enc.EncodeToString(mac.Sum(nil)[:20])
}

func (c *Codec) Encode(id int64) string {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(id)) // #nosec G115 -- the bits as they are; Decode reverses it
	l, r := binary.BigEndian.Uint32(b[:4]), binary.BigEndian.Uint32(b[4:])
	for i := range rounds {
		l, r = r, l^c.round(i, r)
	}
	binary.BigEndian.PutUint32(b[:4], l)
	binary.BigEndian.PutUint32(b[4:], r)
	return enc.EncodeToString(b[:])
}

// Decode returns the ID s encodes. It refuses anything Encode wouldn't
// produce for a positive ID.
func (c *Codec) Decode(s string) (int64, bool) {
	if len(s) != Len {
		return 0, false
	}
	var b [8]byte
	if n, err := enc.Decode(b[:], []byte(s)); err != nil || n != 8 {
		return 0, false
	}
	// 13 characters hold 65 bits: the spare one must be zero, so each ID
	// has a single spelling.
	if enc.EncodeToString(b[:]) != s {
		return 0, false
	}
	l, r := binary.BigEndian.Uint32(b[:4]), binary.BigEndian.Uint32(b[4:])
	for i := rounds; i > 0; i-- {
		l, r = r^c.round(i-1, l), l
	}
	binary.BigEndian.PutUint32(b[:4], l)
	binary.BigEndian.PutUint32(b[4:], r)
	id := int64(binary.BigEndian.Uint64(b[:])) // #nosec G115 -- reverses Encode's conversion
	return id, id > 0
}
