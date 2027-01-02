package quota_test

import (
	"os"
	"strings"
	"testing"

	"github.com/truvity/quota"
)

// The example of docs/reference/plan.md is a Plan that quota takes.
func TestPlanPageExample(t *testing.T) {
	page, err := os.ReadFile("docs/reference/plan.md")
	if err != nil {
		t.Fatal(err)
	}
	_, rest, found := strings.Cut(string(page), "\n```json\n")
	example, _, closed := strings.Cut(rest, "\n```\n")
	if !found || !closed {
		t.Fatal("docs/reference/plan.md has no json block")
	}
	p, err := quota.ParsePlan([]byte(example))
	if err != nil {
		t.Fatalf("the example of docs/reference/plan.md is refused: %v", err)
	}
	if p.Product != "example-shop" || len(p.Lines) != 2 {
		t.Errorf("the example is for %q with %d lines, and the page speaks of example-shop with two", p.Product, len(p.Lines))
	}
}
