package quotablock

import (
	"errors"
	"fmt"
	"net/http"

	"connectrpc.com/connect"

	"atoom.id/common/call"
	"atoom.id/common/codec"
	"atoom.id/socket"

	"github.com/truvity/quota"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
)

// Options is what a host gives the block. The block looks nothing up: its dependencies and its rules are passed in.
type Options struct {
	// Counter is the store of the counters: atoom's store port through package atoomstore, or quota.Memory for a test. Used with Limits
	// and Plans; not with Quota.
	Counter quota.Counter
	// Limits is where the customers' limits live: the product's own data, read and written through quota.Limits (docs/decisions/0006),
	// or quota.MemoryLimits for a test. It is separate from Counter, and there is no default. A host that wants both in one store gives
	// quota.ItemLimits(store) over the store of Counter. Used with Counter and Plans; not with Quota.
	Limits quota.Limits
	// Plans is the host's declaration: one Plan for each product the block serves. They are trusted by their delivery path (the host's code or its own
	// configuration, docs/decisions/0003); the block does not verify them. Used with Counter and Limits; not with Quota.
	Plans []*quota.Plan
	// Quota is a quota.Quota that the host already has, for a host that also calls package quota directly and wants the handler to
	// share its limit cache. Used instead of Counter, Limits and Plans.
	Quota *quota.Quota
	// QuotaOptions are the options of quota.New (WithClock, WithIDMaxAge, WithLimitCache, ...), for Counter and Plans.
	QuotaOptions []quota.Option
	// Rules is the host's rules hook. It is required: use AllowAll for a test.
	Rules Rules
}

// Block is the quota block: a handler of QuotaService over a quota.Quota. It is safe for concurrent use as far as the Counter is.
type Block struct {
	quotav1alpha1connect.UnimplementedQuotaServiceHandler

	q     *quota.Quota
	rules Rules
}

// New checks the options and returns the block. Every problem of the options is named, never a value.
func New(opts Options) (*Block, error) {
	var problems []error
	add := func(format string, args ...any) { problems = append(problems, fmt.Errorf(format, args...)) }
	if opts.Rules == nil {
		add("Rules: the host gives the rules (AllowAll for a test)")
	}
	q := opts.Quota
	switch {
	case q != nil && (opts.Counter != nil || opts.Limits != nil || len(opts.Plans) > 0 || len(opts.QuotaOptions) > 0):
		add("Quota: given with Counter, Limits, Plans or QuotaOptions: give the Quota alone, or the Counter, the Limits and the Plans")
	case q == nil:
		if len(opts.Plans) == 0 {
			add("Plans: the host declared no plan")
		}
		if opts.Counter == nil {
			add("Counter: no counter")
		}
		if opts.Limits == nil {
			add("Limits: no limits (the customers' limits are the product's own store: quota.MemoryLimits for a test, quota.ItemLimits(store) to keep them beside the counters)")
		}
		if len(problems) == 0 {
			var err error
			if q, err = quota.New(opts.Counter, opts.Limits, opts.Plans, opts.QuotaOptions...); err != nil {
				return nil, fmt.Errorf("quotablock: the options: %w", err)
			}
		}
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("quotablock: the options: %w", errors.Join(problems...))
	}
	return &Block{q: q, rules: opts.Rules}, nil
}

// Handler returns the path and the handler of QuotaService, to mount on a socket's mux or on an in-memory transport. A host adds its
// interceptors here (who is calling goes into the context that Rules sees).
//
// The handler has atoom's JSON codec (codec.HandlerOptions): the answer to a JSON request that cannot be read holds no value of the
// request, such as its authorization.
func (b *Block) Handler(opts ...connect.HandlerOption) (string, http.Handler) {
	return quotav1alpha1connect.NewQuotaServiceHandler(b, codec.HandlerOptions(opts...)...)
}

// InProcess serves the block on an in-memory transport (socket.InProcess, atoom's record 0009) and returns the generated client that
// reaches it, and the function that stops it. The client carries the deadline and the correlation id of its caller (call.ClientOptions),
// as it would over a socket; moving the block behind a socket is a change of this line, not of the caller. There is no peer and no
// guard in-process: who may call is the host's rules.
func (b *Block) InProcess(clientOpts ...connect.ClientOption) (client quotav1alpha1connect.QuotaServiceClient, stop func()) {
	return b.InProcessWith(nil, clientOpts...)
}

// InProcessWith is InProcess with handler options, for a host whose interceptors put the caller into the context.
func (b *Block) InProcessWith(handlerOpts []connect.HandlerOption, clientOpts ...connect.ClientOption) (client quotav1alpha1connect.QuotaServiceClient, stop func()) {
	hc, stop := socket.InProcess(b.Handler(handlerOpts...))
	return quotav1alpha1connect.NewQuotaServiceClient(hc, "http://quota", append(call.ClientOptions(), clientOpts...)...), stop
}
