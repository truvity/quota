package quota

import (
	"testing"
	"time"
)

func TestIDTime(t *testing.T) {
	// 2026-12-10T09:30:00Z is 1796895000000 ms.
	if got := testNow.UnixMilli(); got != 1796895000000 {
		t.Fatalf("test clock is %d ms", got)
	}
	got, ok := idTime(opID("anything"))
	if !ok || !got.Equal(testNow) || got.Location() != time.UTC {
		t.Fatalf("idTime = %v, %v; want %v", got, ok, testNow)
	}
	// A vector from RFC 9562, appendix A.6: version 7, time 0x017F22E279B0 ms (2022-02-22T19:22:22Z).
	got, ok = idTime("017f22e2-79b0-7cc3-98c4-dc0c0c07398f")
	if want := time.Date(2022, 2, 22, 19, 22, 22, 0, time.UTC); !ok || !got.Equal(want) {
		t.Fatalf("RFC vector: %v, %v; want %v", got, ok, want)
	}
	for _, bad := range []string{"", "017f22e2-79b0-4cc3-98c4-dc0c0c07398f", "017F22E2-79B0-7CC3-98C4-DC0C0C07398F", "017f22e2-79b0-7cc3-18c4-dc0c0c07398f"} {
		if _, ok := idTime(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}
