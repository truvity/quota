package sidecar

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"connectrpc.com/connect"

	"atoom.id/common/call"
	"atoom.id/socket"
	"atoom.id/transport/gen/atoom/transport/v1alpha1/transportv1alpha1connect"

	"github.com/truvity/audit/emitter"
	"github.com/truvity/audit/emitter/emitterblock"

	"github.com/truvity/quota"
	"github.com/truvity/quota/quotablock"
)

// Service is what a service of the sidecar gives the mux: the path that its Connect handler is mounted at, and the handler.
type Service struct {
	Path    string
	Handler http.Handler
}

// Deps are what the sidecar's services are built from. The command line makes them from its flags; a test passes its own.
type Deps struct {
	// Counter is the store of the counters, for the quota service. With Limits nil the limits are kept beside the counters, as
	// quota.ItemLimits(Counter) (decision 0008, Open: where the limits live).
	Counter quota.Counter
	// Limits is where the customers' limits live; nil means quota.ItemLimits over Counter.
	Limits quota.Limits
	// Transport is the transport port the emit service's emitter hands its messages to; nil means the client of --audit-socket. A test
	// passes a fake.
	Transport transportv1alpha1connect.TransportServiceClient
	// Emitter is a ready emitter for the emit service; nil means one made from the flags. A test passes the kit's.
	Emitter *emitter.Emitter
	// EmitRules are the rules of the emit service; nil means emitterblock.AllowAll behind the guard. A test passes the kit's.
	EmitRules emitterblock.Rules
	// QuotaOptions are added to the options of quota.New, for a test's clock.
	QuotaOptions []quota.Option
	// report writes the log of the services; serve sets it, and nil means no log.
	report *reporter
}

// Config is what the sidecar serves.
type Config struct {
	// Services are the names of the services to serve, in the order given.
	Services []string
	// Plans are the Plans of the quota service, one for each product.
	Plans []*quota.Plan
	// LimitCacheTTL is the time to live of the limit cache of the quota service; 0 means no cache.
	LimitCacheTTL time.Duration
	// Emit is the configuration of the emit service: the emitter's own names, its action table and its transport target.
	Emit EmitConfig
}

// EmitConfig is what audit's emitter needs, as package emitter requires it (emitter.Config): the product, the release, the scope and the
// component, the product's action table, and the transport that carries the messages. It names no option of its own.
type EmitConfig struct {
	// Product, Release, Scope and Component are emitter.Config's, the process's own (the request names none of them).
	Product, Release, Scope, Component string
	// Table is the action table, loaded once at start from --audit-table (emitterblock.LoadTable).
	Table *emitter.Table
	// Socket is the socket of the transport port that the messages go to (--audit-socket).
	Socket string
}

// builder makes the Service of one name.
type builder func(c Config, d Deps) (Service, error)

var (
	registryMu sync.Mutex
	registry   = map[string]builder{}
)

// register is the registration point of the sidecar's services: a service has a name, which --services takes, and a builder that
// turns the configuration and the dependencies into a path and an http.Handler. The quota service registers itself below.
//
// The two services register themselves below: "quota" (quotablock) and "emit" (audit's emitterblock, since emitter/v0.26.0).
func register(name string, b builder) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if _, dup := registry[name]; dup {
		panic("sidecar: the service " + name + " is registered twice")
	}
	registry[name] = b
}

// unregister removes a registration; for a test of the registration point.
func unregister(name string) {
	registryMu.Lock()
	defer registryMu.Unlock()
	delete(registry, name)
}

// ServiceNames are the services that --services accepts, sorted.
func ServiceNames() []string {
	registryMu.Lock()
	defer registryMu.Unlock()
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// checkServices refuses a list of services that is empty, names a service twice or names one the sidecar does not have.
func checkServices(names []string) error {
	if len(names) == 0 {
		return fmt.Errorf("--services is required: one or more of %s", strings.Join(ServiceNames(), ", "))
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	seen := map[string]bool{}
	for _, n := range names {
		if _, ok := registry[n]; !ok {
			return fmt.Errorf("--services: %q is not a service of this sidecar (it has %s)", n, strings.Join(sortedKeys(registry), ", "))
		}
		if seen[n] {
			return fmt.Errorf("--services: %q is named twice", n)
		}
		seen[n] = true
	}
	return nil
}

func sortedKeys(m map[string]builder) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

// mount builds the services that cfg names and mounts them, and the probe, on a mux.
func mount(cfg Config, d Deps) (*http.ServeMux, error) {
	if err := checkServices(cfg.Services); err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+ProbePath, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, name := range cfg.Services {
		registryMu.Lock()
		b := registry[name]
		registryMu.Unlock()
		s, err := b(cfg, d)
		if err != nil {
			return nil, fmt.Errorf("the service %s: %w", name, err)
		}
		mux.Handle(s.Path, s.Handler)
	}
	return mux, nil
}

func init() {
	register("quota", buildQuota)
	register("emit", buildEmit)
}

// buildEmit is the emit service: audit's emitterblock over an emitter built as package emitter requires. The rules are AllowAll behind
// the guard, as for the quota service. No pseudonym key host is configured (audit's page says the way to reach one is planned), so an
// event that names a subject by its identifier is refused by the emitter, and one that carries a ready pseudonym is taken.
func buildEmit(c Config, d Deps) (Service, error) {
	e := d.Emitter
	if e == nil {
		tr := d.Transport
		if tr == nil {
			tr = transportv1alpha1connect.NewTransportServiceClient(socket.Client(c.Emit.Socket), "http://transport", call.ClientOptions()...)
		}
		if d.report != nil {
			tr = watched{TransportServiceClient: tr, report: d.report}
		}
		var err error
		e, err = emitter.New(emitter.Config{
			Product: c.Emit.Product, Release: c.Emit.Release, Scope: c.Emit.Scope, Component: c.Emit.Component,
			Table: c.Emit.Table, Transport: tr,
		})
		if err != nil {
			return Service{}, fmt.Errorf("the emitter: %w", err)
		}
	}
	rules := d.EmitRules
	if rules == nil {
		rules = emitterblock.AllowAll()
	}
	b, err := emitterblock.New(emitterblock.Options{Emitter: e, Rules: rules})
	if err != nil {
		return Service{}, err
	}
	// The block adds atoom's codec and observer itself (codec.HandlerOptions): the answer to a JSON request that cannot be read holds no
	// value of the request. Adding them here too would count each call twice.
	var hopts []connect.HandlerOption
	if d.report != nil {
		hopts = append(hopts, connect.WithInterceptors(d.report.emitErrors()))
	}
	path, h := b.Handler(hopts...)
	return Service{Path: path, Handler: h}, nil
}

// buildQuota is the quota service: quotablock over the counter store and the Plans. The rules are AllowAll behind the guard: one pod has
// one product, the guard is the wall, and the Plans name the products that the process serves (decision 0008).
func buildQuota(c Config, d Deps) (Service, error) {
	if len(c.Plans) == 0 {
		return Service{}, fmt.Errorf("--plan is required with the quota service")
	}
	if d.Counter == nil {
		return Service{}, fmt.Errorf("--store-socket is required with the quota service")
	}
	limits := d.Limits
	if limits == nil {
		items, ok := d.Counter.(quota.Items)
		if !ok {
			return Service{}, fmt.Errorf("the counter store keeps no items, so the limits cannot live beside the counters")
		}
		limits = quota.ItemLimits(items)
	}
	opts := slices.Clone(d.QuotaOptions)
	if d.report != nil {
		opts = append(opts, quota.WithObserver(d.report.quotaEvent))
	}
	if c.LimitCacheTTL > 0 {
		opts = append(opts, quota.WithLimitCache(c.LimitCacheTTL))
	}
	b, err := quotablock.New(quotablock.Options{Counter: d.Counter, Limits: limits, Plans: c.Plans, Rules: quotablock.AllowAll(), QuotaOptions: opts})
	if err != nil {
		return Service{}, err
	}
	path, h := b.Handler()
	return Service{Path: path, Handler: h}, nil
}
