package quota

import "regexp"

// The names and ids that quota takes are those that audit's usage events take too, so that what a product limits can also be recorded:
// a name that audit would refuse at the first record is refused here, when the Plan is read or the call is made. Where the two rules
// differed, both now hold the stricter one. The accepted and refused values are in testdata/usage-names.json, a copy of audit's file.
var (
	// productRE is the name of a product. It begins with a letter, as a meter's name does, so that a meter's name can begin with it.
	productRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)
	// meterRE is the name of a meter, as audit's emitter takes it.
	meterRE = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

	// scopeIDRE is the id of a customer or of an organization: 1 to 128 characters of a closed set, with no slash, which separates the
	// parts of a store key.
	scopeIDRE = regexp.MustCompile(`^[A-Za-z0-9._:+=@~*-]{1,128}$`)
	// addressRE is a value with an "@" between two non-empty parts: an address, and so personal data.
	addressRE = regexp.MustCompile(`[^@]+@[^@]+`)
	// pseudonymRE is the form of audit's pseudonym of a person, p1.<YYYYMM>.<22 characters>. A usage event carries none.
	pseudonymRE = regexp.MustCompile(`p1\.[0-9]{6}\.[A-Za-z0-9_-]{22}`)
)

// scopeIDRule says what validScopeID holds an id to, for a message. A message never repeats the id.
const scopeIDRule = "scope id must be 1 to 128 characters of A-Z, a-z, 0-9 and . _ : + = @ ~ * -, and neither an e-mail address nor a pseudonym"

// validScopeID is true for the id of a customer or of an organization that a counter, a limit and a usage event can all carry.
func validScopeID(s string) bool {
	return scopeIDRE.MatchString(s) && !addressRE.MatchString(s) && !pseudonymRE.MatchString(s)
}
