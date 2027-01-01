package client

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"strings"
)

// ErrOperationID is the error of [OperationIDFor]: the id is not a canonical lower-case UUIDv7, or there is no part. It does not
// repeat the id.
var ErrOperationID = errors.New("quota client: the id must be a canonical lower-case UUIDv7, and there must be a part")

// OperationIDFor makes one operation id out of the caller's id and the content of the work, so that one id counts for one piece of
// work (docs/integrating.md). It is pure.
//
// It is the function quota.OperationIDFor of the root module, with the same results: that one fixes the form. It is here so that a
// product with the thin client does not link the library; clientcontract/ holds the two together.
func OperationIDFor(id string, parts ...string) (string, error) {
	if !isUUIDv7(id) || len(parts) == 0 {
		return "", ErrOperationID
	}

	h := sha256.New() // a hash.Hash never returns an error from a write
	write := func(s string) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(s)))
		_, _ = h.Write(n[:])
		_, _ = io.WriteString(h, s)
	}
	write(id)
	for _, p := range parts {
		write(p)
	}

	u, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
	if err != nil {
		return "", ErrOperationID
	}
	copy(u[6:], h.Sum(nil)) // the time stays, the rest is the digest
	u[6] = u[6]&0x0f | 0x70 // the version
	u[8] = u[8]&0x3f | 0x80 // the variant
	s := hex.EncodeToString(u)
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:], nil
}

// isUUIDv7 reports whether s is a UUIDv7 in its canonical text form: 36 characters, lower-case hexadecimal, hyphens at 8, 13, 18 and
// 23, the version 7 and the variant 10.
func isUUIDv7(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		case 14:
			if c != '7' {
				return false
			}
		case 19:
			if c != '8' && c != '9' && c != 'a' && c != 'b' {
				return false
			}
		default:
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				return false
			}
		}
	}
	return true
}
