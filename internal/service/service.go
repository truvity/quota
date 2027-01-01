package service

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"connectrpc.com/connect"

	"atoom.id/socket"

	"github.com/truvity/quota"
	"github.com/truvity/quota/internal/host"
	"github.com/truvity/quota/quotablock"
)

const (
	// audiencePrefix begins the audience of the callers' tokens: quota-service.<project>.
	audiencePrefix = "quota-service."
	// maxTokenLifetime is the longest life of a token that is accepted; --token-max-lifetime can make it shorter only. A stolen token
	// of a caller that may spend can use up a customer's month, and a counter cannot be lowered.
	maxTokenLifetime = 10 * time.Minute
	// defaultDeadline is the deadline of a call that carries none. It is below the 5 seconds atoom's listener gives the running calls
	// when it stops.
	defaultDeadline = time.Second
	// defaultStoreTimeout is the limit of all store calls of one question, below a client's first try of 200 ms.
	defaultStoreTimeout = 150 * time.Millisecond
)

// Deps are what a test gives in place of what the flags make.
type Deps struct {
	// Counter is the store of the counters. With Limits nil the limits are kept beside the counters, as quota.ItemLimits(Counter).
	Counter quota.Counter
	// Limits is where the customers' limits live.
	Limits quota.Limits
	// QuotaOptions are added to the options of quota.New.
	QuotaOptions []quota.Option
	// Listening, when set, is told the two addresses once both ports are bound.
	Listening func(calls, health net.Addr)
}

// Main runs the command line of cmd/quota-service and returns the exit status. serve runs until SIGINT or SIGTERM.
func Main(version string, args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	slog.SetDefault(slog.New(slog.NewTextHandler(stderr, nil))) // atoom's lines about refused callers go there
	return Run(ctx, version, args, stdout, stderr, nil)
}

// Run is Main with its context and, for a test, its dependencies; the command line passes nil, and serve makes them from its flags.
func Run(ctx context.Context, version string, args []string, stdout, stderr io.Writer, deps *Deps) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: quota-service serve|version")
		return 2
	}
	switch args[0] {
	case "version", "--version":
		_, _ = fmt.Fprintln(stdout, versionString(version))
		return 0
	case "serve":
		err := serve(ctx, version, args[1:], stderr, deps)
		switch {
		case err == nil:
			return 0
		case errors.Is(err, errUsage):
			_, _ = fmt.Fprintln(stderr, "quota-service serve:", err)
			return 2
		default:
			_, _ = fmt.Fprintln(stderr, "quota-service serve:", err)
			return 1
		}
	default:
		_, _ = fmt.Fprintf(stderr, "quota-service: unknown command %q (serve or version)\n", args[0])
		return 2
	}
}

func versionString(stamped string) string {
	if stamped != "" {
		return stamped
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "(devel)"
}

// errUsage is a refusal of the command line.
var errUsage = errors.New("usage")

func usagef(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errUsage, fmt.Sprintf(format, args...))
}

// listenerFlags are the flags of atoom's network listener that this service takes. Its --spiffe-* flags are not here: a caller proves
// itself with a token. --token-max-lifetime is registered apart, to bound it.
var listenerFlags = []string{
	"listen", "tls-cert", "tls-key", "token-issuer", "token-audience", "token-jwks-url", "token-jwks-ca", "token-jwks-bearer-file",
}

// settings are the flags of serve.
type settings struct {
	listener     *flag.FlagSet // atoom's TLSFlags, registered apart
	tls          socket.TLSFlags
	callers      callers
	plans        host.PlanList
	storeSocket  string
	healthListen string
	lifetime     time.Duration
	deadline     time.Duration
	storeTimeout time.Duration
}

func (s *settings) register(fs *flag.FlagSet) {
	s.listener = flag.NewFlagSet("listener", flag.ContinueOnError)
	s.tls.Register(s.listener)
	for _, name := range listenerFlags {
		f := s.listener.Lookup(name)
		fs.Var(f.Value, f.Name, f.Usage)
	}
	s.lifetime = maxTokenLifetime
	fs.Func("token-max-lifetime", "the longest life (exp - iat) of a token accepted (default and most: 10m)", func(v string) error {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 || d > maxTokenLifetime {
			return errors.New("a duration above 0 and at most 10m")
		}
		s.lifetime = d
		return nil
	})
	s.callers = callers{}
	fs.Var(s.callers, "caller", "a caller and its rights, sa:<namespace>/<name>=spend|limits|spend,limits (repeatable, at least one)")
	fs.Var(&s.plans, "plan", "a Plan document, one for each product (repeatable, at least one)")
	fs.StringVar(&s.storeSocket, "store-socket", "", "the socket of an atoom item-port driver that holds the counters and the limits (required)")
	fs.StringVar(&s.healthListen, "health-listen", "", "the TCP address of the health port: GET /livez and /readyz (required)")
	fs.DurationVar(&s.deadline, "default-deadline", defaultDeadline, "the deadline of a call that carries none")
	fs.DurationVar(&s.storeTimeout, "store-timeout", defaultStoreTimeout, "the limit of all store calls of one question")
}

// audience is the value of --token-audience.
func (s *settings) audience() string { return s.listener.Lookup("token-audience").Value.String() }

// check refuses what the service does not start without, beyond what atoom's listener flags ask for (the address, the certificate and
// its key, the issuer).
func (s *settings) check(withStore bool) error {
	// The audience is held to its form, so that a token of another service can never be what this one asks for.
	if project, ok := strings.CutPrefix(s.audience(), audiencePrefix); !ok || project == "" {
		return usagef("--token-audience is required, as %s<project>", audiencePrefix)
	}
	switch {
	case len(s.callers) == 0:
		return usagef("--caller is required: the service has no default caller")
	case len(s.plans) == 0:
		return usagef("--plan is required")
	case s.healthListen == "":
		return usagef("--health-listen is required")
	case withStore && s.storeSocket == "":
		return usagef("--store-socket is required")
	case s.deadline <= 0 || s.storeTimeout <= 0:
		return usagef("--default-deadline and --store-timeout must be above 0")
	case s.storeTimeout >= s.deadline:
		return usagef("--store-timeout must be below --default-deadline")
	}
	return nil
}

func serve(ctx context.Context, version string, args []string, stderr io.Writer, deps *Deps) error {
	fs := flag.NewFlagSet("quota-service serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var s settings
	s.register(fs)
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if fs.NArg() != 0 {
		return usagef("unexpected argument %q", fs.Arg(0))
	}
	if err := s.check(deps == nil); err != nil {
		return err
	}
	plans, err := s.plans.Read()
	if err != nil {
		return err
	}
	if err := oneProduct(plans); err != nil {
		return err
	}

	// The verifier of the tokens fetches keys until the listener has stopped, not only until the signal.
	keys, stopKeys := context.WithCancel(context.WithoutCancel(ctx))
	defer stopKeys()
	if err := s.listener.Set("token-max-lifetime", s.lifetime.String()); err != nil {
		return err
	}
	cfg, err := s.tls.Config(keys)
	if err != nil {
		return usagef("%v", err)
	}
	cfg.Allow = s.callers.allow()
	cfg.DefaultDeadline = s.deadline

	d := Deps{}
	if deps != nil {
		d = *deps
	} else if d.Counter, err = host.OpenStore(ctx, s.storeSocket); err != nil {
		return err
	}
	block, err := newBlock(d, plans, s.storeTimeout)
	if err != nil {
		return err
	}

	// Both ports are bound before either is served.
	bound, err := socket.ListenTLS(cfg)
	if err != nil {
		return err
	}
	defer func() { _ = bound.Close() }()
	healthLn, err := (&net.ListenConfig{}).Listen(ctx, "tcp", s.healthListen)
	if err != nil {
		return fmt.Errorf("--health-listen: %w", err)
	}
	// Not ready as soon as ctx ends, which is before the listener is told to stop; the health port stays open while the calls finish.
	closeHealth := serveHealth(healthLn, func() bool { return ctx.Err() == nil && cfg.Ready() })
	defer closeHealth()

	log := slog.New(slog.NewTextHandler(stderr, nil))
	products := make([]string, 0, len(plans))
	for _, p := range plans {
		products = append(products, p.Product)
	}
	slices.Sort(products)
	log.Info("quota-service serves", "version", versionString(version), "audience", s.audience(),
		"callers", s.callers.String(), "products", strings.Join(products, ","),
		"token_max_lifetime", s.lifetime, "default_deadline", s.deadline, "store_timeout", s.storeTimeout)
	if d.Listening != nil {
		d.Listening(bound.Addr(), healthLn.Addr())
	}

	path, h := block.Handler(connect.WithInterceptors(budget(s.storeTimeout)))
	if err := bound.Serve(ctx, path, h); err != nil {
		return err
	}
	log.Info("quota-service stopped")
	return nil
}

// oneProduct refuses Plans of more than one product: one service serves one product, so that a fault reaches one (record 0011).
func oneProduct(plans []*quota.Plan) error {
	for _, p := range plans {
		if p.Product != plans[0].Product {
			return usagef("--plan: Plans of two products: a quota-service serves exactly one")
		}
	}
	return nil
}

// newBlock makes the quota block over the store, with the budget of the store calls. The rules are AllowAll: who may call is decided by the
// listener's guard, by procedure, and the Plans say which products are served.
func newBlock(d Deps, plans []*quota.Plan, storeTimeout time.Duration) (*quotablock.Block, error) {
	if d.Counter == nil {
		return nil, errors.New("no counter store")
	}
	limits := d.Limits
	if limits == nil {
		items, ok := d.Counter.(quota.Items)
		if !ok {
			return nil, errors.New("the counter store keeps no items, so the limits cannot live beside the counters")
		}
		// To be replaced: record 0011 puts the limits in a table of their own with a marker, which waits for a decision.
		limits = quota.ItemLimits(items)
	}
	store := bounded{counter: d.Counter, limits: limits, limit: storeTimeout}
	return quotablock.New(quotablock.Options{
		Counter: store, Limits: store, Plans: plans, Rules: quotablock.AllowAll(), QuotaOptions: d.QuotaOptions,
	})
}
