package quota

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
)

// PlanKind is the kind of the signed document that carries a Plan (docs/decisions/0003).
const PlanKind = "QuotaPlan"

// MaxCeiling is the largest ceiling a line may hold: the largest integer a JSON number carries exactly, which is also the bound of
// the amounts of audit's usage events.
const MaxCeiling = 1<<53 - 1

// Scope says whose counter it is: one counter per customer, or one per organization, never both for one meter.
type Scope string

const (
	// ScopeCustomer keeps one counter per customer id.
	ScopeCustomer Scope = "customer"
	// ScopeOrganization keeps one counter per organization id.
	ScopeOrganization Scope = "organization"
)

// FailMode says what Admit does when the counter store does not answer. A line declares one, and there is no default.
type FailMode string

const (
	// FailOpen allows the action, with the decision flagged, when the store is unavailable.
	FailOpen FailMode = "open"
	// FailClosed refuses the action as unavailable, never as exhausted, when the store is unavailable.
	FailClosed FailMode = "closed"
)

// Line is one limit of a Plan: a meter, the period it counts in, its ceiling, the scope of its counter and its fail mode.
type Line struct {
	Meter   string   `json:"meter"`
	Period  Period   `json:"period"`
	Ceiling int64    `json:"ceiling"`
	Scope   Scope    `json:"scope"`
	Fail    FailMode `json:"fail"`
}

// Plan is the limits of one product. It holds no price, no name of a customer's tier and no balance: which customer gets which
// ceiling is the product's own business (docs/decisions/0003 says what is open there).
type Plan struct {
	Product string `json:"product"`
	Lines   []Line `json:"lines"`
}

var (
	productRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	// meterRE is the grammar of audit's meter names without the slash, which separates the parts of a counter key.
	meterRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
)

// Line returns the line of meter, and whether the Plan has one.
func (p *Plan) Line(meter string) (Line, bool) {
	for _, l := range p.Lines {
		if l.Meter == meter {
			return l, true
		}
	}
	return Line{}, false
}

// Validate checks the Plan: a product name, at least one line, and in each line a meter name, a period, a ceiling in bounds, a scope
// and a fail mode, all declared, with no meter twice. It reports every fault it finds, joined.
func (p *Plan) Validate() error {
	var errs []error
	bad := func(format string, a ...any) {
		errs = append(errs, fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...))
	}

	if !productRE.MatchString(p.Product) {
		bad("product %q must be 1 to 63 characters of a-z, 0-9 and '-', starting with a letter or digit", p.Product)
	}
	if len(p.Lines) == 0 {
		bad("a plan has at least one line")
	}
	seen := map[string]bool{}
	for i, l := range p.Lines {
		if !meterRE.MatchString(l.Meter) {
			bad("lines[%d].meter %q is not a meter name", i, l.Meter)
		}
		if seen[l.Meter] {
			bad("lines[%d].meter %q is declared twice", i, l.Meter)
		}
		seen[l.Meter] = true
		if !l.Period.Valid() {
			bad("lines[%d].period %q must be month or day", i, string(l.Period))
		}
		if l.Ceiling < 0 || l.Ceiling > MaxCeiling {
			bad("lines[%d].ceiling %d must be between 0 and %d", i, l.Ceiling, int64(MaxCeiling))
		}
		if l.Scope != ScopeCustomer && l.Scope != ScopeOrganization {
			bad("lines[%d].scope %q must be customer or organization", i, string(l.Scope))
		}
		if l.Fail != FailOpen && l.Fail != FailClosed {
			bad("lines[%d].fail %q must be open or closed: a line declares it, and there is no default", i, string(l.Fail))
		}
	}
	return errors.Join(errs...)
}

// planDocument is the payload of the signed document: the kind is in the document's protected header, and is repeated here so that
// a payload cannot be taken for another kind's.
type planDocument struct {
	Kind string `json:"kind"`
	Plan
}

// ParsePlan decodes and validates the payload of a Plan document: one JSON object with the members kind ("QuotaPlan"), product and
// lines, and no other member. A duplicate member is not detected here (see the TODO).
//
// TODO: signature verification. The payload comes out of a signed document, and the host must verify the document before it trusts a
// byte of it: github.com/truvity/atoom/signed, VerifyDocument(doc, PlanKind, publishers), then Compare for the sequence, then
// ParseObject for the payload (it refuses a duplicate member and a nesting deeper than 64, which encoding/json does not). Until that
// is wired, ParsePlan must be given a payload that something else has verified, and a Plan read from an unsigned file is for tests.
func ParsePlan(payload []byte) (*Plan, error) {
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.DisallowUnknownFields()
	var d planDocument
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("%w: plan payload: %w", ErrInvalid, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: plan payload: data after the object", ErrInvalid)
	}
	if d.Kind != PlanKind {
		return nil, fmt.Errorf("%w: plan payload: kind %q, want %q", ErrInvalid, d.Kind, PlanKind)
	}
	p := d.Plan
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return &p, nil
}
