package quota

import (
	"errors"
	"strings"
	"testing"
)

const validPlan = `{
  "kind": "QuotaPlan",
  "product": "url-shortener",
  "lines": [
    {"meter": "links.created", "period": "month", "ceiling": 100, "scope": "customer", "fail": "closed"},
    {"meter": "api.calls", "period": "day", "ceiling": 5000, "scope": "organization", "fail": "open"}
  ]
}`

func TestParsePlanValid(t *testing.T) {
	p, err := ParsePlan([]byte(validPlan))
	if err != nil {
		t.Fatal(err)
	}
	if p.Product != "url-shortener" || len(p.Lines) != 2 {
		t.Fatalf("plan = %+v", p)
	}
	l, ok := p.Line("api.calls")
	want := Line{Meter: "api.calls", Period: PeriodDay, Ceiling: 5000, Scope: ScopeOrganization, Fail: FailOpen}
	if !ok || l != want {
		t.Errorf("Line(api.calls) = %+v, %v; want %+v", l, ok, want)
	}
	if _, ok := p.Line("nope"); ok {
		t.Error("Line(nope) found a line")
	}
}

func TestParsePlanRefuses(t *testing.T) {
	line := func(mut func(m map[string]string)) string {
		m := map[string]string{"meter": `"links.created"`, "period": `"month"`, "ceiling": `100`, "scope": `"customer"`, "fail": `"closed"`}
		mut(m)
		var parts []string
		for k, v := range m {
			parts = append(parts, `"`+k+`":`+v)
		}
		return `{` + strings.Join(parts, ",") + `}`
	}
	plan := func(lines ...string) string {
		return `{"kind":"QuotaPlan","product":"url-shortener","lines":[` + strings.Join(lines, ",") + `]}`
	}
	drop := func(k string) func(map[string]string) { return func(m map[string]string) { delete(m, k) } }
	set := func(k, v string) func(map[string]string) { return func(m map[string]string) { m[k] = v } }

	tests := []struct {
		name    string
		payload string
		want    string // a substring of the error
	}{
		{"not json", `nope`, "plan payload"},
		{"empty", ``, "plan payload"},
		{"two objects", validPlan + validPlan, "data after the object"},
		{"unknown member", `{"kind":"QuotaPlan","product":"p","lines":[],"price":3}`, "unknown field"},
		{"unknown member of a line", plan(line(set("price", "1"))), "unknown field"},
		{"wrong kind", `{"kind":"Meter","product":"p","lines":[]}`, `kind "Meter"`},
		{"no kind", `{"product":"p","lines":[]}`, `kind ""`},
		{"no lines", `{"kind":"QuotaPlan","product":"url-shortener","lines":[]}`, "at least one line"},
		{"bad product", strings.Replace(plan(line(func(map[string]string) {})), "url-shortener", "Url Shortener", 1), "product"},
		{"no meter", plan(line(drop("meter"))), "lines[0].meter"},
		{"meter with a slash", plan(line(set("meter", `"links/created"`))), "lines[0].meter"},
		{"meter with a space", plan(line(set("meter", `"links created"`))), "lines[0].meter"},
		{"duplicate meter", plan(line(func(map[string]string) {}), line(func(map[string]string) {})), "declared twice"},
		{"no period", plan(line(drop("period"))), "lines[0].period"},
		{"week period", plan(line(set("period", `"week"`))), "lines[0].period"},
		{"negative ceiling", plan(line(set("ceiling", "-1"))), "lines[0].ceiling"},
		{"ceiling over the bound", plan(line(set("ceiling", "9007199254740992"))), "lines[0].ceiling"},
		{"fractional ceiling", plan(line(set("ceiling", "1.5"))), "plan payload"},
		{"no scope", plan(line(drop("scope"))), "lines[0].scope"},
		{"tenant scope", plan(line(set("scope", `"tenant"`))), "lines[0].scope"},
		{"no fail mode", plan(line(drop("fail"))), "no default"},
		{"unknown fail mode", plan(line(set("fail", `"closed-ish"`))), "lines[0].fail"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p, err := ParsePlan([]byte(tc.payload))
			if err == nil {
				t.Fatalf("accepted %s as %+v", tc.payload, p)
			}
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("error %v is not ErrInvalid", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q lacks %q", err, tc.want)
			}
		})
	}
}

func TestParsePlanAcceptsZeroAndMaxCeiling(t *testing.T) {
	for _, c := range []string{"0", "9007199254740991"} {
		payload := `{"kind":"QuotaPlan","product":"p","lines":[{"meter":"m","period":"day","ceiling":` + c + `,"scope":"customer","fail":"open"}]}`
		if _, err := ParsePlan([]byte(payload)); err != nil {
			t.Errorf("ceiling %s: %v", c, err)
		}
	}
}

func TestValidateReportsEveryFault(t *testing.T) {
	p := &Plan{Product: "", Lines: []Line{{Meter: "", Period: "", Ceiling: -1, Scope: "", Fail: ""}}}
	err := p.Validate()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"product", "lines[0].meter", "lines[0].period", "lines[0].ceiling", "lines[0].scope", "lines[0].fail"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
}
