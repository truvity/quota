package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"atoom.id/socket"

	"github.com/truvity/quota"
	pb "github.com/truvity/quota/gen/quota/v1alpha1"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
)

// hanging is a store whose every call waits for its context.
type hanging struct{ *quota.Memory }

func (hanging) Add(ctx context.Context, _ string, _, _ int64, _ time.Time, _ string) (quota.AddResult, error) {
	<-ctx.Done()
	return quota.AddResult{}, ctx.Err()
}

func TestStoreLimitLeavesTheCallersContextToTheCaller(t *testing.T) {
	mem := quota.NewMemory()
	store := bounded{counter: hanging{mem}, limits: quota.ItemLimits(mem), limit: 100 * time.Millisecond}
	add := func(ctx context.Context) error {
		_, err := store.Add(ctx, "k", 1, 1, time.Now().Add(time.Hour), "i")
		return err
	}

	if err := add(context.Background()); !errors.Is(err, errStoreSlow) || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the store's own limit: %v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	time.AfterFunc(10*time.Millisecond, cancel)
	if err := add(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("the caller's cancel: %v", err)
	}
	short, stop := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer stop()
	if err := add(short); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("the caller's deadline: %v", err)
	}
}

func TestStoreLimitKeepsTheRefusalAtTheCeiling(t *testing.T) {
	mem := quota.NewMemory()
	store := bounded{counter: mem, limits: quota.ItemLimits(mem), limit: time.Second}
	if _, err := store.Add(context.Background(), "k", 2, 1, time.Now().Add(time.Hour), "i"); !errors.Is(err, quota.ErrCeiling) {
		t.Fatal(err)
	}
}

// counting is a store of items that counts its reads and can fail them for one key.
type counting struct {
	*quota.Memory
	reads      int
	failMarker bool
}

func (c *counting) GetItem(ctx context.Context, key string) ([]byte, bool, error) {
	c.reads++
	if c.failMarker && key == markerKey {
		return nil, false, errors.New("no answer")
	}
	return c.Memory.GetItem(ctx, key)
}

func TestMarkerCostsNoReadPerQuestion(t *testing.T) {
	ctx := context.Background()
	store := &counting{Memory: quota.NewMemory()}
	if err := writeMarker(ctx, store); err != nil {
		t.Fatal(err)
	}
	m := newMarked(store)
	if err := m.check(ctx); err != nil {
		t.Fatal(err)
	}
	store.reads = 0
	r := quota.LimitRequest{Product: "p", Scope: quota.ScopeCustomer, ScopeID: "c", Meter: "m"}
	for range 10 {
		if _, _, err := m.GetLimit(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	if store.reads != 10 {
		t.Fatalf("%d reads for 10 questions", store.reads)
	}

	// Reads of the marker that fail: the last good one counts for markerStale and no longer.
	store.failMarker = true
	if err := m.check(ctx); err == nil || !m.trusted() {
		t.Fatalf("after one failed read: %v, trusted %v", err, m.trusted())
	}
	old := time.Now().Add(-markerStale)
	m.seen.Store(&old)
	if _, _, err := m.GetLimit(ctx, r); !errors.Is(err, errNoMarker) {
		t.Fatalf("a marker read long ago: %v", err)
	}
}

func TestMarkerKeyIsNoLimitsKey(t *testing.T) {
	if strings.HasPrefix(markerKey, "limit/") || strings.Count(markerKey, "/") == 3 {
		t.Fatalf("%q can be a limit's or a counter's key", markerKey)
	}
}

func TestCallerFlag(t *testing.T) {
	for _, good := range []string{"sa:app/web=spend", "sa:app/web=limits", "sa:app/web=spend,limits", "sa:a-1/web.v2=spend"} {
		if err := (callers{}).Set(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
	for _, bad := range []string{
		"", "app/web=spend", "sa:app/web", "sa:app/web=", "sa:app/web=read", "sa:app/web=limits,spend", "sa:app/web=spend,spend",
		"sa:app/web=spend ", " sa:app/web=spend", "sa:app=spend", "sa:/web=spend", "sa:app/=spend", "sa:*/web=spend", "sa:app/*=spend",
		"sa:App/web=spend", "sa:app/web/x=spend", "sa:app/default=spend", "host:node=spend", "sa:app/web=spend=limits",
	} {
		if err := (callers{}).Set(bad); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
	c := callers{}
	if err := c.Set("sa:app/web=spend"); err != nil {
		t.Fatal(err)
	}
	if err := c.Set("sa:app/web=limits"); err == nil {
		t.Error("the same caller twice: accepted")
	}
}

// Every procedure of the contract is in the table, so that a call added to it is decided here and not left closed by accident.
func TestEveryProcedureHasARight(t *testing.T) {
	var methods []string
	rpcs := pb.File_quota_v1alpha1_quota_proto.Services().ByName("QuotaService").Methods()
	for i := range rpcs.Len() {
		methods = append(methods, "/"+quotav1alpha1connect.QuotaServiceName+"/"+string(rpcs.Get(i).Name()))
	}
	if len(procedureRights) != len(methods) {
		t.Fatalf("%d procedures in the table, %d in the contract", len(procedureRights), len(methods))
	}
	for _, m := range methods {
		if _, ok := procedureRights[m]; !ok {
			t.Errorf("%s has no right", m)
		}
	}
	workload := socket.Caller{Kind: socket.CallerWorkload, Workload: socket.Workload{Namespace: "app", ServiceAccount: "web"}}
	c := callers{"sa:app/web": rightSpend | rightLimits}
	if r := c.refuse(workload, "/"+quotav1alpha1connect.QuotaServiceName+"/Reset"); r != reasonProcedure {
		t.Errorf("an unknown procedure: %q", r)
	}
	if r := c.refuse(socket.Caller{Kind: socket.CallerUnix}, quotav1alpha1connect.QuotaServiceAdmitProcedure); r != socket.ReasonCaller {
		t.Errorf("a caller that is not a workload: %q", r)
	}
}
