package sidecar

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"
	"unicode"

	otelapi "go.opentelemetry.io/otel"

	"atoom.id/common/call"
	"atoom.id/otel"
	"atoom.id/socket"
	"atoom.id/store/gen/atoom/store/v1alpha1/storev1alpha1connect"

	"github.com/truvity/audit/emitter/emitterblock"

	"github.com/truvity/quota"
	"github.com/truvity/quota/atoomstore"
)

// ReadMaxBytes is the most bytes the sidecar reads of one request message, compressed or not: atoom's default, 4 MiB, named here so that
// a later change of atoom's default does not change the sidecar's. A larger request is answered resource_exhausted. A request of the
// quota service has no repeated field: it is a few short strings and the caller's opaque authorization, so it is far below the limit;
// the emit service reads at most audit's emitterblock.MaxRequestBytes, which is also 4 MiB.
const ReadMaxBytes = socket.DefaultReadMaxBytes

// Main runs the command line of cmd/quota-sidecar and returns the exit status: 0 on success, 1 on a failure and 2 on a usage error.
// serve runs until SIGINT or SIGTERM.
func Main(version string, args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	slog.SetDefault(newLogger(stderr)) // the lines of the guard and of audit's emitter have the form of ours
	return Run(ctx, version, args, stdout, stderr, nil)
}

// Run is Main with its context, and with the dependencies of the services given (a test passes them; the command line passes nil, and
// serve makes them from its flags).
func Run(ctx context.Context, version string, args []string, stdout, stderr io.Writer, deps *Deps) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "usage: quota-sidecar serve|probe|check|version")
		return 2
	}
	switch args[0] {
	case "version", "--version":
		_, _ = fmt.Fprintln(stdout, versionString(version))
		return 0
	case "serve":
		return serve(ctx, version, args[1:], stderr, deps)
	case "probe":
		return probe(ctx, args[1:], stderr)
	case "check":
		return check(args[1:], stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "quota-sidecar: unknown command %q (serve, probe, check or version)\n", args[0])
		return 2
	}
}

// newLogger is the log of the sidecar: one line of key=value pairs for each event, on stderr.
func newLogger(stderr io.Writer) *slog.Logger { return slog.New(slog.NewTextHandler(stderr, nil)) }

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

// flagsOf is the command line of serve and check.
type flagsOf struct {
	guard         socket.Flags
	socket        string
	services      string
	plans         planList
	cacheTTL      time.Duration
	storeSocket   string
	auditTable    string
	auditProduct  string
	auditRelease  string
	auditScope    string
	auditComp     string
	auditSocket   string
	needSocket    bool
	needStoreFlag bool
	// metrics and telemetry are atoom's flags --metrics and --otel-allow-plain-http; check takes them and does nothing with them.
	metrics   socket.Metrics
	telemetry otel.Options
}

func (f *flagsOf) register(fs *flag.FlagSet) {
	f.guard.Register(fs)
	f.metrics.Register(fs)
	f.telemetry.Register(fs)
	if f.needSocket {
		fs.StringVar(&f.socket, "socket", "", "the UNIX socket to serve on (required)")
	}
	fs.StringVar(&f.services, "services", "", "the services to serve, a comma list of: "+strings.Join(ServiceNames(), ", ")+" (required, no default)")
	fs.Var(&f.plans, "plan", "a Plan document, one for each product (repeatable); required with the quota service")
	fs.DurationVar(&f.cacheTTL, "limit-cache-ttl", 0, "the time to live of the quota service's limit cache; without it there is no cache")
	fs.StringVar(&f.auditTable, "audit-table", "", "the product's action table, the JSON file of audit's emitterblock; required with the emit service")
	fs.StringVar(&f.auditProduct, "audit-product", "", "the product's name in the audit records (emitter.Config.Product); required with the emit service")
	fs.StringVar(&f.auditRelease, "audit-release", "", "the product's release (emitter.Config.Release); required with the emit service")
	fs.StringVar(&f.auditScope, "audit-scope", "", "the scope of the records (emitter.Config.Scope); required with the emit service")
	fs.StringVar(&f.auditComp, "audit-component", "", "the emitting component (emitter.Config.Component); required with the emit service")
	fs.StringVar(&f.auditSocket, "audit-socket", "", "the socket of the transport port that the audit messages go to; required with the emit service")
	if f.needStoreFlag {
		fs.StringVar(&f.storeSocket, "store-socket", "", "the socket of an atoom item-port driver that holds the counters; required with the quota service")
	}
}

// config checks the flags and makes the configuration of the services.
func (f *flagsOf) config() (Config, error) {
	var names []string
	if f.services != "" {
		for _, n := range strings.Split(f.services, ",") {
			names = append(names, strings.TrimSpace(n))
		}
	}
	if err := checkServices(names); err != nil {
		return Config{}, usagef("%v", err)
	}
	if f.cacheTTL < 0 {
		return Config{}, usagef("--limit-cache-ttl must not be negative")
	}
	plans, err := f.plans.read()
	if err != nil {
		return Config{}, err
	}
	if slicesContain(names, "quota") && len(plans) == 0 {
		return Config{}, usagef("--plan is required with the quota service")
	}
	cfg := Config{Services: names, Plans: plans, LimitCacheTTL: f.cacheTTL}
	if slicesContain(names, "emit") {
		if cfg.Emit, err = f.emitConfig(); err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

// emitConfig checks the flags of the emit service and loads the action table, once.
func (f *flagsOf) emitConfig() (EmitConfig, error) {
	for _, r := range []struct{ flag, v string }{
		{"--audit-table", f.auditTable}, {"--audit-product", f.auditProduct}, {"--audit-release", f.auditRelease},
		{"--audit-scope", f.auditScope}, {"--audit-component", f.auditComp}, {"--audit-socket", f.auditSocket},
	} {
		if r.v == "" {
			return EmitConfig{}, usagef("%s is required with the emit service", r.flag)
		}
	}
	// The two make the name <component>@<scope>; the values are not repeated. What else a name may be is audit's rule.
	for _, r := range []struct{ flag, v string }{{"--audit-component", f.auditComp}, {"--audit-scope", f.auditScope}} {
		if strings.ContainsFunc(r.v, func(c rune) bool { return c == '@' || unicode.IsSpace(c) || unicode.IsControl(c) }) {
			return EmitConfig{}, usagef(`%s holds "@", a space or a control character: give the two parts separately, without "@"`, r.flag)
		}
	}
	table, err := emitterblock.LoadTable(f.auditTable)
	if err != nil {
		return EmitConfig{}, fmt.Errorf("--audit-table %s: %w", f.auditTable, err)
	}
	return EmitConfig{Product: f.auditProduct, Release: f.auditRelease, Scope: f.auditScope, Component: f.auditComp, Table: table, Socket: f.auditSocket}, nil
}

// serve serves until ctx ends.
func serve(ctx context.Context, version string, args []string, stderr io.Writer, deps *Deps) int {
	fs := flag.NewFlagSet("quota-sidecar serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	f := flagsOf{needSocket: true, needStoreFlag: true}
	f.register(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, sock, err := f.resolve(fs, true)
	if err != nil {
		return fail(stderr, "quota-sidecar serve", err)
	}
	d := Deps{}
	if deps != nil {
		d = *deps
	} else if slicesContain(cfg.Services, "quota") && f.storeSocket == "" {
		return fail(stderr, "quota-sidecar serve", usagef("--store-socket is required with the quota service"))
	}

	// Telemetry (atoom.id/otel): nothing is sent and no port is opened without an OTEL_ address or --metrics. stderr keeps its lines.
	options := f.telemetry
	options.Service, options.Version, options.Ports = serviceName, versionString(version), ports(cfg.Services)
	options.Stderr = newLogger(stderr).Handler()
	before := slog.Default()
	return otel.Run(ctx, options, &f.metrics, stderr, func(ctx context.Context) int {
		log := newLogger(stderr)
		// Where logs are sent, otel.Run has made the logger that sends the default one; it writes the same line to stderr.
		if sending := slog.Default(); sending != before {
			log = sending
		}
		// The store's client is made here, so that its first calls are counted.
		if deps == nil && slicesContain(cfg.Services, "quota") {
			counter, err := openStore(ctx, f.storeSocket)
			if err != nil {
				return fail(stderr, "quota-sidecar serve", err)
			}
			d.Counter = counter
		}
		d.report = newReporter(log, time.Now)
		stopLog := d.report.start()
		defer stopLog()
		var err error
		if d.report.count, err = newCounters(otelapi.GetMeterProvider(), cfg.Plans); err != nil {
			return fail(stderr, "quota-sidecar serve", err)
		}
		d.report.count.zero(ctx, cfg.Services)
		mux, err := mount(cfg, d)
		if err != nil {
			return fail(stderr, "quota-sidecar serve", err)
		}
		started := []any{"version", versionString(version), "services", strings.Join(cfg.Services, ",")}
		if slicesContain(cfg.Services, "emit") {
			// The name that the transport driver beside the sidecar must be given; the sidecar cannot see the driver's setting.
			started = append(started, "transport_emitter", cfg.Emit.Component+"@"+cfg.Emit.Scope)
		}
		log.Info("quota-sidecar starting", started...)
		if err := socket.Serve(ctx, sock, "/", mux); err != nil {
			return fail(stderr, "quota-sidecar serve", err)
		}
		stopLog() // before the last line, so that it is the last
		log.Info("quota-sidecar stopped")
		return 0
	})
}

// resolve checks the arguments left over and the flags, and makes the configuration of the services and of the socket.
func (f *flagsOf) resolve(fs *flag.FlagSet, withSocket bool) (Config, socket.Config, error) {
	if fs.NArg() != 0 {
		return Config{}, socket.Config{}, usagef("unexpected argument %q", fs.Arg(0))
	}
	var sock socket.Config
	if withSocket {
		if f.socket == "" {
			return Config{}, socket.Config{}, usagef("--socket is required")
		}
		var err error
		if sock, err = f.guard.Config(f.socket); err != nil {
			return Config{}, socket.Config{}, usagef("%v", err)
		}
		sock.Allow = withOwnUID(sock.Allow, ownUID())
		sock.ReadMaxBytes = ReadMaxBytes
	}
	cfg, err := f.config()
	if err != nil {
		return Config{}, socket.Config{}, err
	}
	return cfg, sock, nil
}

// check makes what serve would make from the same flags, and serves nothing: it holds the Plans and the flags to their rules, for CI.
func check(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("quota-sidecar check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	f := flagsOf{}
	f.register(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, _, err := f.resolve(fs, false)
	if err != nil {
		return fail(stderr, "quota-sidecar check", err)
	}
	if err := checkTelemetry(f.telemetry, cfg, f.metrics.Wanted()); err != nil {
		_, _ = fmt.Fprintln(stderr, "quota-sidecar check:", err)
		return 2 // as serve answers a wrong setting of the telemetry
	}
	return 0
}

// checkTelemetry holds the OTEL_ settings of the environment to atoom's rules, as serve does. atoom.id/otel has no call that only
// judges them, so it is started and shut down at once: Start opens no connection, and a Shutdown whose time is already over sends
// nothing. No listener is opened for the metrics.
func checkTelemetry(options otel.Options, cfg Config, metrics bool) error {
	options.Service, options.Ports = serviceName, ports(cfg.Services)
	options.Stderr, options.Prometheus = slog.DiscardHandler, metrics
	t, err := otel.Start(context.Background(), options)
	if err != nil {
		return err
	}
	over, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancel()
	t.Shutdown(over)
	return nil
}

// probe is the exec probe of the container.
func probe(ctx context.Context, args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("quota-sidecar probe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("socket", "", "the UNIX socket of the sidecar (required)")
	timeout := fs.Duration("timeout", DefaultProbeTimeout, "the time to wait for the answer")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *path == "" || fs.NArg() != 0 || *timeout <= 0 {
		_, _ = fmt.Fprintln(stderr, "quota-sidecar probe: --socket is required, and --timeout must be above 0")
		return 2
	}
	if err := Probe(ctx, *path, *timeout); err != nil {
		_, _ = fmt.Fprintln(stderr, "quota-sidecar:", err)
		return 1
	}
	return 0
}

// fail prints err and returns the exit status it calls for.
func fail(stderr io.Writer, name string, err error) int {
	_, _ = fmt.Fprintln(stderr, name+":", err)
	if errors.Is(err, errUsage) {
		return 2
	}
	return 1
}

// openStore is the counter store on the socket of an atoom item-port driver. Check refuses a driver that cannot serve counters or the
// idempotency key; it does not call the store.
func openStore(ctx context.Context, path string) (quota.Counter, error) {
	client := storev1alpha1connect.NewItemServiceClient(socket.Client(path), "http://store", call.ClientOptions()...)
	s, err := atoomstore.New(client)
	if err != nil {
		return nil, err
	}
	if err := s.Check(ctx); err != nil {
		return nil, fmt.Errorf("--store-socket: %w", err)
	}
	return s, nil
}

func slicesContain(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// planList is a repeatable --plan.
type planList []string

func (l *planList) String() string { return strings.Join(*l, ",") }

func (l *planList) Set(s string) error {
	if s == "" {
		return errors.New("a path")
	}
	*l = append(*l, s)
	return nil
}

// read parses every Plan file. A message names the path and the Plan's own reason, never a value.
func (l planList) read() ([]*quota.Plan, error) {
	var plans []*quota.Plan
	for _, p := range l {
		b, err := os.ReadFile(p) //nolint:gosec // the path is the operator's flag
		if err != nil {
			return nil, fmt.Errorf("--plan: %s cannot be read", p)
		}
		plan, err := quota.ParsePlan(b)
		if err != nil {
			return nil, fmt.Errorf("--plan %s: %w", p, err)
		}
		plans = append(plans, plan)
	}
	return plans, nil
}
