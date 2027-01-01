package quota

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"io"
	"strings"
)

// OperationIDFor makes one operation id out of the caller's id and the content of the work, so that one id counts for one piece of
// work: the same id with the same parts gives the same value, and with other parts another value. It is pure.
//
// The result is a canonical lower-case UUIDv7 with the time of id, so the period it counts in is the one of id. The parts are taken
// in their order, each with its own length: ("a", "bc") and ("ab", "c") differ.
//
// The form is fixed, so that another program can make the same value. The input of SHA-256 is, for id (its 36 character text) and
// then each part, the length in bytes as 8 bytes big-endian and then the bytes. Of the 16 bytes of id, bytes 0 to 5 stay and bytes 6
// to 15 become the first 10 bytes of the digest; then the version 7 and the variant 10 are set.
//
// The error is an InvalidError with ReasonID: id is not a canonical lower-case UUIDv7, or there is no part.
func OperationIDFor(id string, parts ...string) (string, error) {
	if _, ok := idTime(id); !ok {
		return "", invalid(ReasonID, "id", "id is not a canonical lower-case UUIDv7")
	}
	if len(parts) == 0 {
		return "", invalid(ReasonID, "", "no part to make an operation id from")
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
		return "", invalid(ReasonID, "id", "id is not a canonical lower-case UUIDv7")
	}
	copy(u[6:], h.Sum(nil))
	u[6] = u[6]&0x0f | 0x70 // the version
	u[8] = u[8]&0x3f | 0x80 // the variant
	s := hex.EncodeToString(u)
	return s[0:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:], nil
}
