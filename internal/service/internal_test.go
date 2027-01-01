package service

import (
	"context"
	"errors"
	"net/http"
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

func TestMarkerKeyIsNoLimitsKey(t *testing.T) {
	if strings.HasPrefix(markerKey, "limit/") || strings.Count(markerKey, "/") == 3 {
		t.Fatalf("%q can be a limit's or a counter's key", markerKey)
	}
}

func TestALongerDeadlineIsCut(t *testing.T) {
	var got time.Duration
	h := cut(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		until, _ := r.Context().Deadline()
		got = time.Until(until)
	}), maxDeadline)
	for _, tc := range []struct{ asked, most, least time.Duration }{
		{time.Hour, maxDeadline, maxDeadline - time.Second},
		{0, maxDeadline, maxDeadline - time.Second},
		{time.Second, time.Second, 0},
	} {
		ctx, cancel := context.Background(), context.CancelFunc(func() {})
		if tc.asked > 0 {
			ctx, cancel = context.WithTimeout(ctx, tc.asked)
		}
		h.ServeHTTP(nil, (&http.Request{}).WithContext(ctx))
		cancel()
		if got > tc.most || got <= tc.least {
			t.Errorf("asked %s: %s", tc.asked, got)
		}
	}
}

func TestBudgets(t *testing.T) {
	b := budgets{question: 150 * time.Millisecond, write: time.Second, meters: 3, deadline: time.Second}
	if got := b.listenerDeadline(); got != 1500*time.Millisecond {
		t.Errorf("the listener's deadline: %s", got)
	}
	for procedure, want := range map[string]time.Duration{
		quotav1alpha1connect.QuotaServiceAdmitProcedure:       150 * time.Millisecond,
		quotav1alpha1connect.QuotaServiceGetLimitProcedure:    150 * time.Millisecond,
		quotav1alpha1connect.QuotaServiceSetLimitProcedure:    time.Second,
		quotav1alpha1connect.QuotaServiceDeleteLimitProcedure: time.Second,
		quotav1alpha1connect.QuotaServiceUsageProcedure:       210 * time.Millisecond,
	} {
		if got := b.of(procedure); got != want {
			t.Errorf("%s: %s, want %s", procedure, got, want)
		}
	}
	usage := quotav1alpha1connect.QuotaServiceUsageProcedure
	if got := (budgets{question: 150 * time.Millisecond, meters: 500, deadline: 2 * time.Second}).of(usage); got != usageMost {
		t.Errorf("many meters: %s", got)
	}
	// From 43 meters the sum passes the default deadline, which the budget stays under.
	for _, deadline := range []time.Duration{defaultDeadline, 200 * time.Millisecond} {
		for _, meters := range []int{1, 42, 43, 500} {
			if got := (budgets{question: 150 * time.Millisecond, meters: meters, deadline: deadline}).of(usage); got >= deadline {
				t.Errorf("%d meters, deadline %s: %s", meters, deadline, got)
			}
		}
	}
	if got := (budgets{question: 3 * time.Second, meters: 1, deadline: 4 * time.Second}).of(usage); got != 3*time.Second {
		t.Errorf("a long --store-timeout: %s", got)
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
