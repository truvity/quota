package clientcontract_test

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/truvity/quota"
	"github.com/truvity/quota/client"
)

// TestSameOperationID: client.OperationIDFor and quota.OperationIDFor give the same values, and refuse the same input.
func TestSameOperationID(t *testing.T) {
	same := func(id string, parts ...string) {
		t.Helper()
		want, werr := quota.OperationIDFor(id, parts...)
		got, gerr := client.OperationIDFor(id, parts...)
		if got != want || (gerr == nil) != (werr == nil) {
			t.Errorf("OperationIDFor(%q, %.80q): the client gives %q, %v; quota gives %q, %v", id, parts, got, gerr, want, werr)
		}
		if gerr != nil && id != "" && strings.Contains(gerr.Error(), id) {
			t.Errorf("the error repeats the id %q", id)
		}
	}

	const id = "0190a0a0-0000-7000-8000-00000000000a"
	ids := []string{
		id,
		"00000000-0000-7000-8000-000000000000",
		"ffffffff-ffff-7fff-bfff-ffffffffffff",
		"019b7c1e-1234-7abc-9def-0123456789ab",
		"019b7c1e-1234-7abc-a000-000000000001",
	}
	edges := [][]string{
		nil,
		{},
		{""},
		{"", ""},
		{"a"},
		{"a", "bc"},
		{"ab", "c"},
		{"abc"},
		{"a\x00b"},
		{"\xff\xfe not UTF-8"},
		{"https://example.com/\u00e9"},
		{"e\u0301"},
		{strings.Repeat("x", 1<<20)},
		make([]string, 1000),
	}
	for _, i := range ids {
		for _, p := range edges {
			same(i, p...)
		}
	}
	for _, bad := range []string{
		"", "not-a-uuid", strings.ToUpper(id), "urn:uuid:" + id, "{" + id + "}", id + " ", id[:35],
		"0190a0a0000070008000" + "00000000000a",
		"0190a0a0-0000-4000-8000-00000000000a", // version 4
		"0190a0a0-0000-7000-c000-00000000000a", // another variant
		"0190a0a0-0000-7000-7000-00000000000a",
		"0190a0a0-0000-7000-8000-00000000000g",
		"0190a0a0_0000-7000-8000-00000000000a",
	} {
		same(bad, "a")
	}

	// Random ids and parts, the same in every run.
	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // test values
	for range 2000 {
		random := fmt.Sprintf("%08x-%04x-7%03x-%x%03x-%012x", r.Uint32(), r.Uint32N(1<<16), r.Uint32N(1<<12), 8+r.Uint32N(4), r.Uint32N(1<<12), r.Uint64N(1<<48))
		parts := make([]string, 1+r.IntN(4))
		for i := range parts {
			b := make([]byte, r.IntN(80))
			for j := range b {
				b[j] = byte(r.Uint32N(256)) //nolint:gosec // below 256
			}
			parts[i] = string(b)
		}
		if _, err := client.OperationIDFor(random, parts...); err != nil {
			t.Fatalf("a good id was refused: %s", random)
		}
		same(random, parts...)
	}
}
