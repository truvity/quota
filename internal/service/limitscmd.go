package service

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/truvity/quota"
	"github.com/truvity/quota/internal/host"
)

// commandTimeout is the time of one store call of init-limits and copy-limits.
const commandTimeout = 5 * time.Second

// samePath says whether two paths name one socket, as far as the file system can tell.
func samePath(a, b string) bool {
	resolve := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if target, err := filepath.EvalSymlinks(p); err == nil {
			p = target
		}
		return p
	}
	if resolve(a) == resolve(b) {
		return true
	}
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

// openItems is the items of the store on the socket at path.
func openItems(ctx context.Context, name, path string) (quota.Items, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	store, err := host.OpenStore(ctx, path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	items, ok := store.(quota.Items)
	if !ok {
		return nil, fmt.Errorf("%s: the store keeps no items", name)
	}
	return items, nil
}

// initHelp is the help of init-limits.
const initHelp = `usage: quota-service init-limits --limits-store-socket <path> --plan <file>
       quota-service init-limits --remove --store-socket <path> --plan <file>

Writes the marker of the Plan's product into the limits' table, once. Only for a new, empty table. After a
restore the marker comes back with the data; if it does not, the restore is not complete. It refuses when a
marker is there already.

Give it the limits' socket, never the counters'. A marker in the counters' table makes quota-service refuse to
start ("both sockets lead to one table"). The way back is --remove with --store-socket, the counters' socket: it
deletes the one item quota-service/limits-marker there, and only when that is this product's. --remove does not
take --limits-store-socket: a limits' table in use keeps its marker.

`

// writeMarker writes the marker of product.
func writeMarker(ctx context.Context, items quota.Items, product string) error {
	return items.PutItem(ctx, markerKey, []byte(markerValue(product)))
}

// initLimits is quota-service init-limits: it writes the marker into the limits' store, or removes it.
func initLimits(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("quota-service init-limits", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var plans host.PlanList
	limitsPath := fs.String("limits-store-socket", "", "the socket of the driver of the limits' table (to write the marker)")
	countersPath := fs.String("store-socket", "", "the socket of the driver of the counters' table (with --remove)")
	fs.Var(&plans, "plan", "the Plan document of the product whose table this is (required)")
	remove := fs.Bool("remove", false, "remove the marker of the Plan's product from the counters' table instead")
	fs.Usage = func() {
		_, _ = io.WriteString(stderr, initHelp)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	name, path, other := "--limits-store-socket", *limitsPath, *countersPath
	if *remove {
		name, path, other = "--store-socket", *countersPath, *limitsPath
	}
	if path == "" || other != "" || len(plans) == 0 || fs.NArg() != 0 {
		return usagef("init-limits takes --limits-store-socket and --plan, or --remove, --store-socket and --plan, and no argument")
	}
	product, err := oneProductOf(plans)
	if err != nil {
		return err
	}
	items, err := openItems(ctx, name, path)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	have, found, err := readMarker(ctx, items)
	if err != nil {
		return err
	}
	if *remove {
		switch {
		case !found:
			return errors.New("there is no marker to remove")
		case have != markerValue(product):
			return errors.New("the marker there is not this product's: it is left")
		}
		if err := items.DeleteItem(ctx, markerKey); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stdout, "the marker is removed")
		return nil
	}
	switch {
	case found && have == markerValue(product):
		return errors.New("the marker is there already: init-limits is only for a new, empty table")
	case found:
		return errors.New("the table holds the marker of another product: it is left")
	}
	if err := writeMarker(ctx, items, product); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, "the marker is written")
	return nil
}

// listed is one line of the list of copy-limits.
type listed struct {
	line int
	r    quota.LimitRequest
}

// readList reads the customers and meters that copy-limits works on: one a line, "<product> <scope> <scope-id> <meter>", with empty
// lines and lines that start with "#" left out. Each is held to the Plan before anything is written. A message names the line, never its
// content, which holds a customer's id.
func readList(ctx context.Context, r io.Reader, plans []*quota.Plan) ([]listed, error) {
	// A Quota over an empty memory has the rules of GetLimit: the product, the meter, the scope and the id.
	empty := quota.NewMemory()
	rules, err := quota.New(empty, quota.ItemLimits(empty), plans)
	if err != nil {
		return nil, err
	}
	var out []listed
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		f := strings.Fields(sc.Text())
		if len(f) == 0 || strings.HasPrefix(f[0], "#") {
			continue
		}
		if len(f) != 4 {
			return nil, fmt.Errorf("--list line %d: not <product> <scope> <scope-id> <meter>", n)
		}
		req := quota.LimitRequest{Product: f[0], Scope: quota.Scope(f[1]), ScopeID: f[2], Meter: f[3]}
		if _, _, err := rules.GetLimit(ctx, req); err != nil {
			reason, field, _ := quota.InvalidReason(err)
			return nil, fmt.Errorf("--list line %d: refused by the Plan: %s %s", n, reason, field)
		}
		out = append(out, listed{line: n, r: req})
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("--list: %w", err)
	}
	return out, nil
}

// errDifferent is a copy that does not compare equal, and errNothing one that had nothing to copy.
var (
	errDifferent = errors.New("the two stores differ")
	errNothing   = errors.New("no listed customer has a limit in the source: is it the right one, and the right list?")
)

// probeKey is no limit's key. An item written under it in the target and seen in the source says that both are one table.
const probeKey = "quota-service/copy-probe"

// oneTableUnder says whether from and to lead to one table. It writes to the target only, and removes what it wrote.
func oneTableUnder(ctx context.Context, from, to quota.Items) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return false, err
	}
	value := []byte(hex.EncodeToString(b[:]))
	if err := to.PutItem(ctx, probeKey, value); err != nil {
		return false, fmt.Errorf("--to: %w", err)
	}
	seen, found, errFrom := from.GetItem(ctx, probeKey)
	if err := to.DeleteItem(ctx, probeKey); err != nil {
		return false, fmt.Errorf("--to: %w", err)
	}
	if errFrom != nil {
		return false, fmt.Errorf("--from: %w", errFrom)
	}
	return found && bytes.Equal(seen, value), nil
}

// copyLimits copies the limit of each listed customer and meter from one store to the other, one at a time, and then compares them. It
// never scans and never deletes: a limit that the source lacks and the target has is reported and left. A limit of the target that
// differs from the source's is reported and left too, unless overwrite says otherwise, and also then when it is the newer one by the
// time of its write. Two limits are one when their ceiling and the time they take effect are: the time of the write says which of two
// is the newer and nothing else. showIDs adds the customer's id to
// a line about a difference, and the text of a store's error, which can hold it.
func copyLimits(ctx context.Context, from, to quota.Items, list []listed, showIDs, overwrite bool, stdout io.Writer) error {
	source, target := quota.ItemLimits(from), quota.ItemLimits(to)
	say := func(l listed, what string, err error) {
		line := fmt.Sprintf("line %d: product %s, meter %s: %s", l.line, l.r.Product, l.r.Meter, what)
		if showIDs {
			line += fmt.Sprintf(" (%s %s)", l.r.Scope, l.r.ScopeID)
			if err != nil {
				line += ": " + err.Error()
			}
		}
		_, _ = fmt.Fprintln(stdout, line)
	}
	get := func(limits quota.Limits, r quota.LimitRequest) (quota.Limit, bool, error) {
		ctx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		return limits.GetLimit(ctx, r)
	}

	var copied, same, kept, newer, none, failed, different int
	for _, l := range list {
		v, found, err := get(source, l.r)
		switch {
		case err != nil:
			failed++
			say(l, "the source could not be read", err)
		case !found:
			none++
			if showIDs {
				say(l, "no limit in the source", nil)
			}
		default:
			old, there, err := get(target, l.r)
			switch {
			case err != nil:
				failed++
				say(l, "the target could not be read", err)
				continue
			case there && equalLimits(old, v):
				same++
				continue
			case there && !overwrite:
				kept++ // the comparison below reports it
				continue
			case there && old.UpdatedAt.After(v.UpdatedAt):
				newer++
				say(l, "the target's limit is newer than the source's: not overwritten", nil)
				continue
			}
			put, cancel := context.WithTimeout(ctx, commandTimeout)
			err = target.PutLimit(put, l.r, v)
			cancel()
			if err != nil {
				failed++
				say(l, "the limit could not be written", err)
				continue
			}
			copied++
		}
	}
	for _, l := range list {
		a, inSource, errA := get(source, l.r)
		b, inTarget, errB := get(target, l.r)
		what := ""
		switch {
		case errA != nil || errB != nil:
			failed++
			say(l, "could not be compared", errors.Join(errA, errB))
		case inSource && !inTarget:
			what = "the target has no limit"
		case !inSource && inTarget:
			what = "the target has a limit that the source has not"
		case inSource && !equalLimits(a, b):
			what = "the limits differ"
		}
		if what != "" {
			different++
			say(l, what, nil)
		}
	}
	if kept > 0 {
		_, _ = fmt.Fprintf(stdout, "%d limits of the target differ and were not overwritten: --overwrite replaces them\n", kept)
	}
	if newer > 0 {
		_, _ = fmt.Fprintf(stdout, "%d limits of the target are newer than the source's and were not overwritten\n", newer)
	}
	if none > 0 {
		_, _ = fmt.Fprintf(stdout, "%d of the %d listed have no limit in the source (--show-ids names them)\n", none, len(list))
	}
	_, _ = fmt.Fprintf(stdout, "listed %d, copied %d, there already %d, without a limit in the source %d, different %d, failed %d\n",
		len(list), copied, same, none, different, failed)
	if different > 0 || failed > 0 {
		return errDifferent
	}
	if none == len(list) {
		return errNothing
	}
	return nil
}

// equalLimits says whether two stored limits are one.
func equalLimits(a, b quota.Limit) bool {
	return a.Ceiling == b.Ceiling && a.ValidFrom.Equal(b.ValidFrom)
}

// copyHelp is the help of copy-limits.
const copyHelp = `usage: quota-service copy-limits --from <path> --to <path> --list <file> --plan <file>

Copies the limit of each listed customer and meter from one store to the other, and then compares them.
Nobody may write limits in either store while it runs: it reads a limit and then writes it, so a limit
written in between is lost, and the comparison may not show it.

`

// copyLimitsCommand is quota-service copy-limits.
func copyLimitsCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("quota-service copy-limits", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var plans host.PlanList
	from := fs.String("from", "", "the socket of the driver that holds the limits now (required)")
	to := fs.String("to", "", "the socket of the driver of the service's limits' table, which has the marker (required)")
	list := fs.String("list", "", `a file of "<product> <scope> <scope-id> <meter>" lines (required)`)
	showIDs := fs.Bool("show-ids", false, "name the customer's id in a line about a difference")
	overwrite := fs.Bool("overwrite", false, "replace a limit of the target that differs from the source's")
	fs.Var(&plans, "plan", "the product's Plan document, which the list is held to (required)")
	fs.Usage = func() {
		_, _ = io.WriteString(stderr, copyHelp)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if *from == "" || *to == "" || *list == "" || len(plans) == 0 || fs.NArg() != 0 {
		return usagef("--from, --to, --list and --plan are required, and no argument is taken")
	}
	if samePath(*from, *to) {
		return usagef("--from and --to are the same socket")
	}
	parsed, err := plans.Read()
	if err != nil {
		return err
	}
	file, err := os.Open(*list)
	if err != nil {
		return fmt.Errorf("--list: %s cannot be read", *list)
	}
	defer func() { _ = file.Close() }()
	entries, err := readList(ctx, file, parsed)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		return errors.New("--list names no customer")
	}
	product, err := oneProductOf(plans)
	if err != nil {
		return err
	}
	source, err := openItems(ctx, "--from", *from)
	if err != nil {
		return err
	}
	target, err := openItems(ctx, "--to", *to)
	if err != nil {
		return err
	}
	check, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	if err := checkMarker(check, target, product); err != nil {
		return fmt.Errorf("--to: %w", err)
	}
	switch one, err := oneTableUnder(ctx, source, target); {
	case err != nil:
		return err
	case one:
		return errors.New("--from and --to lead to one table: there is nothing to copy")
	}
	return copyLimits(ctx, source, target, entries, *showIDs, *overwrite, stdout)
}
