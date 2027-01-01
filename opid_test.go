package quota

import (
	"context"
	"errors"
	"testing"
	"time"
)

// mustOperationIDFor is OperationIDFor for a test that expects no error.
func mustOperationIDFor(t testing.TB, id string, parts ...string) string {
	t.Helper()
	got, err := OperationIDFor(id, parts...)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The vectors of the fixed form: another program makes the same values, bit for bit.
func TestOperationIDForVectors(t *testing.T) {
	const id = "0190a0a0-0000-7000-8000-00000000000a"
	for _, c := range []struct{ key, text, want string }{
		{"", "https://example.com/a", "0190a0a0-0000-76c6-9d58-2e70582dc2a6"},
		{"", "https://example.com/b", "0190a0a0-0000-7599-b425-02a581cbe3c4"},
		{"a", "bc", "0190a0a0-0000-7b67-a1a0-1846ff7d6551"},
		{"ab", "c", "0190a0a0-0000-7876-88e5-c0aa8b65a68c"},
		{"k", "https://example.com/\u00e9", "0190a0a0-0000-7868-9d37-9b89a80ffead"},
	} {
		if got := mustOperationIDFor(t, id, c.key, c.text); got != c.want {
			t.Errorf("OperationIDFor(%q, %q, %q) = %s, want %s", id, c.key, c.text, got, c.want)
		}
	}
}

func TestOperationIDFor(t *testing.T) {
	id := opID("op")
	a := mustOperationIDFor(t, id, "a", "bc")
	if again := mustOperationIDFor(t, id, "a", "bc"); again != a {
		t.Errorf("the same input gave %s and %s", a, again)
	}
	for name, parts := range map[string][]string{
		"the parts cut elsewhere":  {"ab", "c"},
		"the parts joined":         {"abc"},
		"the parts in other order": {"bc", "a"},
		"an empty part more":       {"a", "bc", ""},
	} {
		if got := mustOperationIDFor(t, id, parts...); got == a {
			t.Errorf("%s: the same value %s", name, got)
		}
	}
	if got := mustOperationIDFor(t, opID("other"), "a", "bc"); got == a {
		t.Errorf("another id: the same value %s", got)
	}

	want, _ := idTime(id)
	if got, ok := idTime(a); !ok || !got.Equal(want) {
		t.Errorf("idTime(%s) = %v, %v; want %v", a, got, ok, want)
	}
}

func TestOperationIDForRefuses(t *testing.T) {
	const id = "0190a0a0-0000-7000-8000-00000000000a"
	for name, c := range map[string]struct {
		id    string
		parts []string
		field string
	}{
		"empty id":      {"", []string{"a"}, "id"},
		"not a UUID":    {"not-a-uuid", []string{"a"}, "id"},
		"upper case":    {"0190A0A0-0000-7000-8000-00000000000A", []string{"a"}, "id"},
		"version 4":     {"0190a0a0-0000-4000-8000-00000000000a", []string{"a"}, "id"},
		"other variant": {"0190a0a0-0000-7000-c000-00000000000a", []string{"a"}, "id"},
		"URN form":      {"urn:uuid:" + id, []string{"a"}, "id"},
		"no part":       {id, nil, ""},
	} {
		got, err := OperationIDFor(c.id, c.parts...)
		reason, field, ok := InvalidReason(err)
		if got != "" || !errors.Is(err, ErrInvalid) || !ok || reason != ReasonID || field != c.field {
			t.Errorf("%s: %q, %v (reason %q, field %q)", name, got, err, reason, field)
		}
	}
}

// Whatever the id's time and the parts are, the result is a canonical UUIDv7 with the same time.
func FuzzOperationIDFor(f *testing.F) {
	f.Add(uint64(0), "op", "", "")
	f.Add(uint64(testNow.UnixMilli()), "op", "a", "https://example.com/a")
	f.Add(uint64(1<<48-1), "last", "\x00\xff", "\u00e9")
	f.Fuzz(func(t *testing.T, ms uint64, name, a, b string) {
		at := time.UnixMilli(int64(ms & (1<<48 - 1)))
		got := mustOperationIDFor(t, opIDAt(at, name), a, b)
		if gotAt, ok := idTime(got); !ok || !gotAt.Equal(at) {
			t.Fatalf("idTime(%q) = %v, %v; want %v", got, gotAt, ok, at)
		}
	})
}

// With the memory counter, one id and one content count once, and the same id with other content counts again.
func TestOperationIDForAdmit(t *testing.T) {
	ctx := context.Background()
	q := newTestQuota(t, NewMemory().WithClock(func() time.Time { return testNow }))

	admit := func(content string) Decision {
		r := create("op")
		r.ID = mustOperationIDFor(t, r.ID, content)
		d, err := q.Admit(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if d := admit("https://example.com/a"); !d.Allowed() || d.Replayed || d.Total != 1 {
		t.Fatalf("first: %+v", d)
	}
	if d := admit("https://example.com/a"); !d.Allowed() || !d.Replayed || d.Total != 1 {
		t.Fatalf("the same content: %+v", d)
	}
	if d := admit("https://example.com/b"); !d.Allowed() || d.Replayed || d.Total != 2 {
		t.Fatalf("other content: %+v", d)
	}
}
