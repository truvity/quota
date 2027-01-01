package quota

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/truvity/audit/emitter"
)

// testdata/usage-names.json is audit's emitter/vectors/usage-names.json, byte for byte.
const (
	usageNamesFile   = "testdata/usage-names.json"
	usageNamesSHA256 = "d1fc80aaf164bb71ee700276ac465c005829335591e28ed0bafb9dd9823d03b3"
)

type nameValues struct{ Accept, Refuse []string }

func TestUsageNamesFileIsAuditsCopy(t *testing.T) {
	raw, err := os.ReadFile(usageNamesFile)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if got := hex.EncodeToString(sum[:]); got != usageNamesSHA256 {
		t.Errorf("%s has sha256 %s, want %s: the file is copied from audit (emitter/vectors/usage-names.json) and is changed only together with it",
			usageNamesFile, got, usageNamesSHA256)
	}
}

// The values of audit's file, and a few of quota's own, go through the calls that a product makes, not only through the patterns.
func TestNames(t *testing.T) {
	raw, err := os.ReadFile(usageNamesFile)
	if err != nil {
		t.Fatal(err)
	}
	var file map[string]json.RawMessage
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	delete(file, "comment")
	// quota has no units: it counts what a meter names, and the unit is the Meter document's in audit.
	delete(file, "unit")

	line := func(meter string) Line {
		return Line{Meter: meter, Period: PeriodMonth, Ceiling: 1, Scope: ScopeCustomer, Fail: FailClosed}
	}
	parse := func(product, meter string) error {
		doc, err := json.Marshal(planDocument{Kind: PlanKind, Plan: Plan{Product: product, Lines: []Line{line(meter)}}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = ParsePlan(doc)
		return err
	}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	ctx := context.Background()

	// id makes every call that takes the id of a customer or of an organization, and holds them to one answer.
	id := func(scope Scope) func(string) error {
		return func(s string) error {
			l := line("example.a")
			l.Scope = scope
			q, err := New(NewMemory(), NewMemoryLimits(), []*Plan{{Product: "example", Lines: []Line{l}}}, WithClock(func() time.Time { return now }))
			if err != nil {
				t.Fatal(err)
			}
			limit := LimitRequest{Product: "example", Scope: scope, ScopeID: s, Meter: "example.a"}
			// OperationIDFor binds an id to content and has no rule about names: the customer's id as a part of it is never refused.
			opID, err := OperationIDFor(opIDAt(now, "names"), s)
			if err != nil {
				t.Fatalf("OperationIDFor with the part %q: %v", s, err)
			}
			_, admit := q.Admit(ctx, AdmitRequest{Product: "example", Scope: scope, ScopeID: s, Meter: "example.a", Amount: 1, ID: opID})
			set := q.SetLimit(ctx, SetLimitRequest{Product: "example", Scope: scope, ScopeID: s, Meter: "example.a", Ceiling: 1})
			_, _, get := q.GetLimit(ctx, limit)
			_, usage := q.Usage(ctx, UsageRequest{Product: "example", Scope: scope, ScopeID: s})
			del := q.DeleteLimit(ctx, limit)
			for call, err := range map[string]error{"SetLimit": set, "GetLimit": get, "Usage": usage, "DeleteLimit": del} {
				if (err == nil) != (admit == nil) {
					t.Errorf("%s id %q: Admit and %s disagree: %v, %v", scope, s, call, admit, err)
				}
			}
			return admit
		}
	}

	// The keys are those of audit's file. customer_id is the form of an organization's id too.
	calls := map[string][]func(string) error{
		"product_id":  {func(s string) error { return parse(s, "example.a") }},
		"meter":       {func(s string) error { return parse("example", s) }},
		"customer_id": {id(ScopeCustomer), id(ScopeOrganization)},
	}
	// audit's own checks, which every value below is put to as well.
	audits := map[string]func(string) bool{
		"product_id": emitter.ValidProductID, "meter": emitter.ValidMeter, "customer_id": emitter.ValidCustomerID,
	}
	// Values that audit's file does not hold.
	own := map[string]nameValues{
		"product_id": {
			Accept: []string{"a" + strings.Repeat("b", 62)},
			Refuse: []string{"a" + strings.Repeat("b", 63)},
		},
		"meter": {
			Accept: []string{"example.pages.read"},
			Refuse: []string{"Example.pages", "example:pages", "example/pages", "example pages", "2.pages", ".pages", "_pages", "example.pagés"},
		},
	}
	if len(file) != len(calls) {
		t.Fatalf("the file has %d kinds of names that quota takes, want %d", len(file), len(calls))
	}
	for kind, ways := range calls {
		var n nameValues
		if err := json.Unmarshal(file[kind], &n); err != nil {
			t.Fatal(fmt.Errorf("%s: %w", kind, err))
		}
		if len(n.Accept) == 0 || len(n.Refuse) == 0 {
			t.Errorf("%s: no accepted or no refused values", kind)
		}
		for _, s := range append(n.Accept, own[kind].Accept...) {
			if !audits[kind](s) {
				t.Errorf("%s %q: quota takes it and audit refuses it", kind, s)
			}
		}
		for _, s := range append(n.Refuse, own[kind].Refuse...) {
			if audits[kind](s) {
				t.Errorf("%s %q: quota refuses it and audit takes it", kind, s)
			}
		}
		for _, call := range ways {
			for _, s := range append(n.Accept, own[kind].Accept...) {
				if err := call(s); err != nil {
					t.Errorf("%s %q is refused: %v", kind, s, err)
				}
			}
			for _, s := range append(n.Refuse, own[kind].Refuse...) {
				if err := call(s); !errors.Is(err, ErrInvalid) {
					t.Errorf("%s %q: got %v, want ErrInvalid", kind, s, err)
				}
			}
		}
	}
}
