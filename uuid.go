package quota

import "time"

// IDSkew is how far ahead of the clock of Admit the time inside an operation id may be: the allowance for two clocks that disagree.
// It is the same bound as the one audit's emitter holds between a message's id and its record time. An id further ahead is a request
// error (docs/decisions/0002). How far behind the clock an id may be is IDMaxAge, which is not this.
const IDSkew = 2 * time.Minute

// idTime reads the time of a UUIDv7 (RFC 9562, section 5.7) in its canonical text form: 36 characters, lower-case hexadecimal, hyphens at
// 8, 13, 18 and 23, the version 7 and the variant 10. It is the 48-bit Unix time in milliseconds the first six bytes hold. ok is false
// for anything else, including an upper-case form, a braced or URN form, and a UUID of another version.
func idTime(s string) (t time.Time, ok bool) {
	if len(s) != 36 {
		return time.Time{}, false
	}
	var ms uint64
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return time.Time{}, false
			}
			continue
		}
		var v byte
		switch {
		case c >= '0' && c <= '9':
			v = c - '0'
		case c >= 'a' && c <= 'f':
			v = c - 'a' + 10
		default:
			return time.Time{}, false
		}
		switch {
		case i < 8:
			ms = ms<<4 | uint64(v)
		case i >= 9 && i < 13:
			ms = ms<<4 | uint64(v)
		case i == 14 && v != 7: // the version
			return time.Time{}, false
		case i == 19 && v&0xc != 0x8: // the variant: 10xx
			return time.Time{}, false
		}
	}
	return time.UnixMilli(int64(ms)).UTC(), true
}
