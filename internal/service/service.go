package service

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	stdlog "log"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"connectrpc.com/connect"
	otelapi "go.opentelemetry.io/otel"

	"atoom.id/otel"
	"atoom.id/socket"
	"atoom.id/store/gen/atoom/store/v1alpha1/storev1alpha1connect"

	"github.com/truvity/quota"
	"github.com/truvity/quota/gen/quota/v1alpha1/quotav1alpha1connect"
	"github.com/truvity/quota/internal/host"
	"github.com/truvity/quota/quotablock"
)

const (
	// serviceName is service.name of the telemetry; OTEL_SERVICE_NAME replaces it.
	serviceName = "quota-service"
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
	// defaultWriteTimeout is the limit of all store calls of SetLimit and DeleteLimit, which nobody's work waits for.
	defaultWriteTimeout = time.Second
	// maxDeadline is the longest deadline of a call, and so the most of each time limit: below the 5 seconds atom's listener gives
	// the running calls when it stops. A caller's longer deadline is cut to it.
	maxDeadline = 4 * time.Second
	// maxMessage is the largest message of a call, on the wire and once decompressed. The largest message of the contract is under
	// 1 KiB but for the field authorization, which this service does not read.
	maxMessage = 64 << 10
)

// Deps are what a test gives in place of what the flags make.
type Deps struct {
	// Counter is the store of the counters.
	Counter quota.Counter
	// LimitItems is the store of the customers' limits.
	LimitItems quota.Items
	// QuotaOptions are added to the options of quota.New.
	QuotaOptions []quota.Option
	// Listening, when set, is told the two addresses once both ports are bound.
	Listening func(calls, health net.Addr)
}

const usage = "usage: quota-service serve|check|init-limits|copy-limits|version"

// Main runs the command line of cmd/quota-service and returns the exit status. serve runs until SIGINT or SIGTERM.
func Main(version string, args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	slog.SetDefault(slog.New(slog.NewTextHandler(stderr, nil))) // atoom's own lines go there
	return Run(ctx, version, args, stdout, stderr, nil)
}

// Run is Main with its context and, for a test, its dependencies; the command line passes nil, and serve makes them from its flags.
func Run(ctx context.Context, version string, args []string, stdout, stderr io.Writer, deps *Deps) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, usage)
		return 2
	}
	name := "quota-service " + args[0]
	switch args[0] {
	case "version", "--version":
		_, _ = fmt.Fprintln(stdout, host.Version(version))
		return 0
	case "serve":
		return serve(ctx, version, args[1:], stderr, deps)
	case "check":
		return exit(stderr, name, check(ctx, args[1:], stderr))
	case "init-limits":
		return exit(stderr, name, initLimits(ctx, args[1:], stdout, stderr))
	case "copy-limits":
		return exit(stderr, name, copyLimitsCommand(ctx, args[1:], stdout, stderr))
	default:
		_, _ = fmt.Fprintf(stderr, "quota-service: unknown command %q\n%s\n", args[0], usage)
		return 2
	}
}

// errUsage is a refusal of the command line.
var errUsage = errors.New("usage")

func usagef(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errUsage, fmt.Sprintf(format, args...))
}

// exit prints err, if there is one, and returns the exit status it calls for.
func exit(stderr io.Writer, name string, err error) int {
	if err == nil {
		return 0
	}
	_, _ = fmt.Fprintln(stderr, name+":", err)
	if errors.Is(err, errUsage) {
		return 2
	}
	return 1
}

// listenerFlags are the flags of atoom's network listener that this service takes. Its --spiffe-* flags are not here: a caller proves
// itself with a token. --token-max-lifetime is registered apart, to bound it.
var listenerFlags = []string{
	"listen", "tls-cert", "tls-key", "token-issuer", "token-audience", "token-jwks-url", "token-jwks-ca", "token-jwks-bearer-file",
}

// settings are the flags of serve and check.
type settings struct {
	listener     *flag.FlagSet // atoom's TLSFlags, registered apart
	tls          socket.TLSFlags
	callers      callers
	plans        host.PlanList
	storeSocket  string
	limitsSocket string
	healthListen string
	lifetime     time.Duration
	deadline     time.Duration
	storeTimeout time.Duration
	writeTimeout time.Duration
	// metrics and telemetry are atoom's flags --metrics and --otel-allow-plain-http.
	metrics        socket.Metrics
	metricsAddress string // the value of --metrics, which atoom's type does not give back
	telemetry      otel.Options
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
	fs.Var(&s.plans, "plan", "the Plan document of the one product (at least one)")
	fs.StringVar(&s.storeSocket, "store-socket", "", "the socket of an atoom item-port driver that holds the counters (required by serve)")
	fs.StringVar(&s.limitsSocket, "limits-store-socket", "", "the socket of another driver, over the limits' own table (required by serve)")
	fs.StringVar(&s.healthListen, "health-listen", "", "the TCP address of the health port: GET /livez and /readyz (required by serve)")
	fs.DurationVar(&s.deadline, "default-deadline", defaultDeadline, "the deadline of a call that carries none")
	fs.DurationVar(&s.storeTimeout, "store-timeout", defaultStoreTimeout, "the limit of all store calls of one question")
	fs.DurationVar(&s.writeTimeout, "store-write-timeout", defaultWriteTimeout, "the limit of all store calls of SetLimit and DeleteLimit")
	metrics := flag.NewFlagSet("metrics", flag.ContinueOnError)
	s.metrics.Register(metrics)
	fs.Func("metrics", metrics.Lookup("metrics").Usage, func(v string) error {
		s.metricsAddress = v
		return metrics.Set("metrics", v)
	})
	s.telemetry.Register(fs)
}

// audience is the value of --token-audience.
func (s *settings) audience() string { return s.listener.Lookup("token-audience").Value.String() }

// load refuses what does not hold by itself, whatever the installation, and reads the Plans. serve asks for more: the listener, the
// health port and the stores.
func (s *settings) load(fs *flag.FlagSet) ([]*quota.Plan, error) {
	if fs.NArg() != 0 {
		return nil, usagef("unexpected argument %q", fs.Arg(0))
	}
	// The audience is held to its form, so that a token of another service can never be what this one asks for.
	if project, ok := strings.CutPrefix(s.audience(), audiencePrefix); !ok || !namespaceRE.MatchString(project) {
		return nil, usagef("--token-audience is required, as %s<project>, the project a name of a-z, 0-9 and '-'", audiencePrefix)
	}
	switch {
	case len(s.callers) == 0:
		return nil, usagef("--caller is required: the service has no default caller")
	case len(s.plans) == 0:
		return nil, usagef("--plan is required")
	case s.deadline <= 0 || s.storeTimeout <= 0 || s.writeTimeout <= 0:
		return nil, usagef("--default-deadline, --store-timeout and --store-write-timeout must be above 0")
	case s.deadline > maxDeadline || s.writeTimeout > maxDeadline-writeMargin:
		return nil, usagef("--default-deadline must be at most %s and --store-write-timeout at most %s, below the stop's grace",
			maxDeadline, maxDeadline-writeMargin)
	case s.storeTimeout >= s.deadline:
		return nil, usagef("--store-timeout must be below --default-deadline")
	case s.storeSocket != "" && s.limitsSocket != "" && samePath(s.storeSocket, s.limitsSocket):
		return nil, usagef("--limits-store-socket is the socket of --store-socket: the limits have a table and a driver of their own")
	}
	if err := s.checkAddresses(); err != nil {
		return nil, err
	}
	plans, err := s.plans.Read()
	if err != nil {
		return nil, err
	}
	return plans, oneProduct(plans)
}

// oneProductOf is the product of the Plans of the files.
func oneProductOf(files host.PlanList) (string, error) {
	plans, err := files.Read()
	if err != nil {
		return "", err
	}
	if err := oneProduct(plans); err != nil {
		return "", err
	}
	return plans[0].Product, nil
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

// ports are the calls the service serves and makes: atoom counts them and their errors.
func ports() *otel.Ports {
	return &otel.Ports{
		Serves: []string{
			quotav1alpha1connect.QuotaServiceAdmitProcedure, quotav1alpha1connect.QuotaServiceSetLimitProcedure,
			quotav1alpha1connect.QuotaServiceGetLimitProcedure, quotav1alpha1connect.QuotaServiceDeleteLimitProcedure,
			quotav1alpha1connect.QuotaServiceUsageProcedure,
		},
		Calls: []string{storev1alpha1connect.ItemServiceName},
	}
}

// errOneTable is two store sockets that lead to one table.
var errOneTable = fmt.Errorf("%w: --store-socket holds the marker of the limits' store, so both sockets lead to one table: "+
	"the counters and the limits have a table each", errUsage)

// oneTable says errOneTable when the store of the counters holds the marker. Any other error is a store that did not answer.
func oneTable(ctx context.Context, counter quota.Counter) error {
	items, ok := counter.(quota.Items)
	if !ok {
		return nil // it cannot hold a marker
	}
	ctx, cancel := context.WithTimeout(ctx, markerTimeout)
	defer cancel()
	switch _, present, err := readMarker(ctx, items); {
	case err != nil:
		return err
	case present:
		return errOneTable
	}
	return nil
}

// check holds the flags, the Plan and the OTEL_ settings to the rules that serve holds them to, for CI: it opens no port, reads no
// certificate and fetches no key. With --listen the flags are taken to be serve's whole command line, and what serve requires is
// required. With --store-socket it also looks for the limits' marker there, and passes when nothing answers.
func check(ctx context.Context, args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("quota-service check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var s settings
	s.register(fs)
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	plans, err := s.load(fs)
	if err != nil {
		return err
	}
	if err := s.checkWholeCommandLine(); err != nil {
		return err
	}
	if err := s.checkIssuer(); err != nil {
		return err
	}
	empty := quota.NewMemory()
	if _, err := quota.New(empty, quota.ItemLimits(empty), plans); err != nil {
		return err
	}
	options := s.telemetry
	options.Service, options.Ports = serviceName, ports()
	if err := host.CheckTelemetry(options, s.metrics.Wanted()); err != nil {
		return usagef("%v", err)
	}
	if s.storeSocket == "" {
		return nil
	}
	open, cancel := context.WithTimeout(ctx, markerTimeout)
	defer cancel()
	counter, err := host.OpenStore(open, s.storeSocket)
	if err == nil {
		err = oneTable(ctx, counter)
	}
	switch {
	case errors.Is(err, errOneTable):
		return err
	case err != nil:
		_, _ = fmt.Fprintln(stderr, "quota-service check: the counter store does not answer, so whether it holds the limits' table was not checked:", err)
	}
	return nil
}

// serve serves until ctx ends, and returns the exit status.
func serve(ctx context.Context, version string, args []string, stderr io.Writer, deps *Deps) int {
	const name = "quota-service serve"
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var s settings
	s.register(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	plans, err := s.load(fs)
	if err == nil {
		switch {
		case s.healthListen == "":
			err = usagef("--health-listen is required")
		case deps == nil && s.storeSocket == "":
			err = usagef("--store-socket is required")
		case deps == nil && s.limitsSocket == "":
			err = usagef("--limits-store-socket is required")
		}
	}
	if err != nil {
		return exit(stderr, name, err)
	}

	// Telemetry (atoom.id/otel): nothing is sent and no port is opened without an OTEL_ address or --metrics. stderr keeps its lines.
	options := s.telemetry
	options.Service, options.Version, options.Ports = serviceName, host.Version(version), ports()
	options.Stderr = slog.NewTextHandler(stderr, nil)
	before := slog.Default()
	return otel.Run(ctx, options, &s.metrics, stderr, func(ctx context.Context) int {
		log := slog.New(slog.NewTextHandler(stderr, nil))
		// Where logs are sent, otel.Run has made the logger that sends the default one; it writes the same line to stderr.
		if sending := slog.Default(); sending != before {
			log = sending
		}
		return exit(stderr, name, s.run(ctx, version, plans, log, deps))
	})
}

func (s *settings) run(ctx context.Context, version string, plans []*quota.Plan, log *slog.Logger, deps *Deps) error {
	// What runs beside the calls (the verifier's fetch of keys) goes on until the listener has stopped, not only until the signal.
	beside, stopBeside := context.WithCancel(context.WithoutCancel(ctx))
	defer stopBeside()
	if err := s.listener.Set("token-max-lifetime", s.lifetime.String()); err != nil {
		return err
	}
	cfg, err := s.tls.Config(beside)
	if err != nil {
		return usagef("%v", err)
	}
	report, err := newReporter(ctx, log, otelapi.GetMeterProvider(), plans)
	if err != nil {
		return err
	}
	stopLog := report.start()
	defer stopLog()
	cfg.Allow = s.callers.allow()
	b := budgets{question: s.storeTimeout, write: s.writeTimeout, deadline: s.deadline, places: make(chan struct{}, mostCalls)}
	for _, p := range plans {
		b.meters += len(p.Lines)
	}
	b.full = report.busy
	cfg.DefaultDeadline = b.listenerDeadline()
	cfg.OnRefused = report.refused
	cfg.Logger = slog.New(withoutRefusals{log.Handler()})
	cfg.ReadMaxBytes = maxMessage
	// A failed TLS handshake is a line of the standard logger, one for each.
	previous := stdlog.Writer()
	stdlog.SetOutput(handshakeLog{report: report, next: previous})
	defer stdlog.SetOutput(previous)

	d := Deps{}
	if deps != nil {
		d = *deps
	} else {
		open, cancelOpen := context.WithTimeout(ctx, commandTimeout)
		defer cancelOpen()
		if d.Counter, err = host.OpenStore(open, s.storeSocket); err != nil {
			return err
		}
		if d.LimitItems, err = openItems(ctx, "--limits-store-socket", s.limitsSocket); err != nil {
			return err
		}
	}
	if d.Counter == nil || d.LimitItems == nil {
		return errors.New("no store of the counters, or none of the limits")
	}
	limits := newMarked(d.LimitItems, plans[0].Product)
	limits.missing = report.markerMissing
	switch err := oneTable(ctx, d.Counter); {
	case errors.Is(err, errOneTable):
		return err
	case err != nil:
		log.Warn("the counter store does not answer: whether it holds the limits' table was not checked", "cause", cause(err))
	}
	// A look for the marker at the start, for the log only: the calls look for themselves. A store that does not answer keeps
	// nothing from starting.
	look, cancelLook := context.WithTimeout(ctx, markerTimeout)
	_ = limits.check(look)
	cancelLook()

	store := bounded{
		counter: d.Counter, limits: limits, limit: s.storeTimeout,
		silent: report.silent(plans[0].Product), panicked: report.panicked,
	}
	// The rules are AllowAll: who may call is decided by the listener's guard, by procedure, and the Plan says which product is served.
	block, err := quotablock.New(quotablock.Options{
		Counter: store, Limits: store, Plans: plans, Rules: quotablock.AllowAll(),
		QuotaOptions: append(slices.Clone(d.QuotaOptions), quota.WithObserver(report.quotaEvent)),
	})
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

	log.Info("quota-service serves", "version", host.Version(version), "audience", s.audience(), "callers", s.callers.String(),
		"product", plans[0].Product, "token_max_lifetime", s.lifetime, "default_deadline", s.deadline, "store_timeout", s.storeTimeout, "store_write_timeout", s.writeTimeout)
	if d.Listening != nil {
		d.Listening(bound.Addr(), healthLn.Addr())
	}

	path, h := block.Handler(connect.WithInterceptors(b.interceptor(), limits.afterUsage(store, report.quotaEvent)))
	if err := bound.Serve(ctx, path, cut(h, maxDeadline)); err != nil {
		return err
	}
	stopLog() // before the last line, so that it is the last
	log.Info("quota-service stopped")
	return nil
}
