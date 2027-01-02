package service_test

// The examples of the documentation site, run against the service. The site takes the code from this file and what the code prints
// from testdata/site/, so that a page never shows code that does not run or an answer that quota did not give.
// The pages under docs/ hold copies of both, and a test (hack/sitedocs) keeps them equal.
//
// The code of one example stands between the lines "site:begin NAME" and "site:end NAME"; what it prints is testdata/site/NAME.txt.
// The regions "common" (what all examples use) and "set-limit" print nothing. After a change of an example, write the files anew with
// `go test ./service/ -run TestSiteExamples -update-site` in postgrescontract/, and read the difference.
//
// The made-up product is a shop that counts exports. The service has no setting for its clock, so a date or a time would differ from
// run to run: the examples print none.

import (
	"bytes"
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/truvity/quota/client"
	quotav1alpha1 "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

var updateSite = flag.Bool("update-site", false, "write testdata/site/ from what the site's examples print")

const shopPlanText = `{"kind":"QuotaPlan","product":"example-shop","lines":[
 {"meter":"exports","period":"month","ceiling":100,"scope":"customer","fail":"closed"}]}`

func shopPlan(s *stack) { s.planText = shopPlanText }

// site:begin common

// export is the question "may this customer make one more export?". The id names the piece of work: a UUIDv7, made once and kept
// for every retry.
func export(customerID, operationID string) *quotav1alpha1.AdmitRequest {
	return &quotav1alpha1.AdmitRequest{
		Product: "example-shop",
		Scope:   quotav1alpha1.Scope_SCOPE_CUSTOMER,
		ScopeId: customerID,
		Meter:   "exports",
		Amount:  1,
		Id:      operationID,
	}
}

// show prints what Admit returned. A refusal carries no count, so used and left are printed for a yes only.
func show(out *bytes.Buffer, d client.Decision) {
	fmt.Fprintf(out, "work=%t reason=%s limit=%d", d.Work, d.Reason, d.Answer.GetCeiling())
	if d.Work {
		fmt.Fprintf(out, " used=%d left=%d", d.Answer.GetTotal(), d.Answer.GetRemaining())
	}
	if d.Answer.GetReplayed() {
		fmt.Fprint(out, " replayed=true")
	}
	fmt.Fprintln(out)
}

// site:end common

// site:begin set-limit

// exportLimit gives one customer a limit of its own, in place of the Plan's 100 a month.
func exportLimit(customerID string, ceiling int64) *quotav1alpha1.SetLimitRequest {
	return &quotav1alpha1.SetLimitRequest{
		Product: "example-shop",
		Scope:   quotav1alpha1.Scope_SCOPE_CUSTOMER,
		ScopeId: customerID,
		Meter:   "exports",
		Ceiling: ceiling,
	}
}

// site:end set-limit

// site:begin operation-id

// makeOperationID makes the id of one piece of work, a UUIDv7 in lower case. Make it once, when the work starts, keep it with
// the work, and send it again with every retry.
func makeOperationID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

// site:end operation-id

// quota takes the ids that the page's function makes, and the client can bind one to the content of the work.
func TestMakeOperationID(t *testing.T) {
	id, err := makeOperationID()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.OperationIDFor(id, "report-1", "csv"); err != nil {
		t.Fatalf("the client does not take %q: %v", id, err)
	}
}

// shop is the thin client as the made-up shop sets it up.
func (s *stack) shop(t *testing.T) *client.Client {
	t.Helper()
	tokenFile := filepath.Join(s.dir, "shop-token")
	if err := os.WriteFile(tokenFile, []byte(s.token(t, audience, "both", time.Now().Add(10*time.Minute))), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := client.New(client.Config{
		BaseURL: "https://" + s.a.addr,
		NewTransport: func() http.RoundTripper {
			tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: s.roots, MinVersion: tls.VersionTLS13}, ForceAttemptHTTP2: true}
			t.Cleanup(tr.CloseIdleConnections)
			return tr
		},
		Tokens:   client.FileToken(tokenFile),
		Times:    roomy,
		NoAnswer: map[string]client.Rule{"exports": client.Refuse},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// operationIDs makes UUIDv7 ids of one instant with a running number. The instant cannot be a fixed one, because the service refuses
// an id of long ago; being one for the whole test, it puts every count of the test into one month, also when the month ends meanwhile.
func operationIDs() func() string {
	ms := time.Now().UnixMilli()
	n := 0
	return func() string {
		n++
		return fmt.Sprintf("%08x-%04x-7000-8000-%012x", ms>>16, ms&0xffff, n)
	}
}

func TestSiteExamples(t *testing.T) {
	// A slow machine gets long times, so that it changes no answer.
	s := newStack(t, patient, shopPlan)
	quota := s.shop(t)
	newOperationID := operationIDs()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	siteExample(t, "admitted", func(out *bytes.Buffer) error {
		// site:begin admitted
		if _, err := quota.SetLimit(ctx, exportLimit("customer-a", 3)); err != nil {
			return err
		}
		d, err := quota.Admit(ctx, export("customer-a", newOperationID()))
		if err != nil {
			return err
		}
		show(out, d)
		// site:end admitted
		return nil
	})

	siteExample(t, "limit-reached", func(out *bytes.Buffer) error {
		// site:begin limit-reached
		if _, err := quota.SetLimit(ctx, exportLimit("customer-b", 3)); err != nil {
			return err
		}
		for range 4 {
			d, err := quota.Admit(ctx, export("customer-b", newOperationID()))
			if err != nil {
				return err
			}
			show(out, d)
		}
		// site:end limit-reached
		return nil
	})

	siteExample(t, "same-id-twice", func(out *bytes.Buffer) error {
		// site:begin same-id-twice
		if _, err := quota.SetLimit(ctx, exportLimit("customer-c", 3)); err != nil {
			return err
		}
		first := newOperationID()
		// The export, its retry with the same id, and then another export.
		for _, id := range []string{first, first, newOperationID()} {
			d, err := quota.Admit(ctx, export("customer-c", id))
			if err != nil {
				return err
			}
			show(out, d)
		}
		// site:end same-id-twice
		return nil
	})
}

// siteExample runs one example and compares what it printed with its file. It also checks that the file of the test has the region
// that the site takes the code from.
func siteExample(t *testing.T, name string, run func(out *bytes.Buffer) error) {
	t.Helper()
	source, err := os.ReadFile("site_examples_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, region := range []string{"common", name} {
		for _, mark := range []string{"// site:begin " + region + "\n", "// site:end " + region + "\n"} {
			if n := strings.Count(string(source), mark); n != 1 {
				t.Fatalf("the mark %q stands %d times in the source, want 1", strings.TrimSpace(mark), n)
			}
		}
	}
	var out bytes.Buffer
	if err := run(&out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	file := filepath.Join("testdata", "site", name+".txt")
	if *updateSite {
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, out.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file) //nolint:gosec // a file of this package, named by the test
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != string(want) {
		t.Errorf("%s prints:\n%s%s holds:\n%s", name, out.String(), file, want)
	}
}
