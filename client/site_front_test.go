package client_test

// The example of the documentation site's front page (site/src/pages/index.astro). The page holds the lines between the marks, and a test
// (hack/sitedocs) keeps the two equal. It is compiled here, and not run.

// site:begin front
import (
	"context"
	"fmt"
	"log"

	"github.com/truvity/quota/client"
	quotav1alpha1 "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

// What to do when quota does not answer, for each thing you count. Given to client.New as NoAnswer.
var noAnswer = map[string]client.Rule{"exports": client.Refuse}

func export(ctx context.Context, quota *client.Client, customerID, operationID string, makeExport func() error) error {
	d, err := quota.Admit(ctx, &quotav1alpha1.AdmitRequest{
		Product: "example-shop",
		Scope:   quotav1alpha1.Scope_SCOPE_CUSTOMER, // whose count this is
		ScopeId: customerID,
		Meter:   "exports", // the meter: what you count
		Amount:  1,
		Id:      operationID, // made once, kept for every retry
	})
	if err != nil {
		return err // your request ended, or noAnswer has no rule for the meter: do not work
	}
	if !d.Work { // no. d.Reason is "exhausted" when the limit is reached
		return fmt.Errorf("export refused: %s", d.Reason)
	}
	if d.Reason != client.ReasonAdmitted { // let through: the service or the database did not answer
		log.Printf("export without a sure count: %s", d.Reason)
	}
	return makeExport() // yes
}

// site:end front

var (
	_ = export
	_ = noAnswer
)
