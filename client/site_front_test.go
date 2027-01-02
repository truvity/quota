package client_test

import (
	"context"
	"fmt"

	"github.com/truvity/quota/client"
	v1alpha1 "github.com/truvity/quota/client/gen/quotaclient/v1alpha1"
)

// The example of the documentation site's front page (site/src/pages/index.astro). The page holds the lines between the marks, without
// their first tab, and a test (hack/sitedocs) keeps the two equal. It is compiled here, and not run.
func export(ctx context.Context, quota *client.Client, customerID, operationID string, makeExport func() error) error {
	// site:begin front
	d, err := quota.Admit(ctx, &v1alpha1.AdmitRequest{
		Product: "example-shop",
		Scope:   v1alpha1.Scope_SCOPE_CUSTOMER,
		ScopeId: customerID,
		Meter:   "exports", // what you count
		Amount:  1,
		Id:      operationID, // the same on a retry
	})
	if err != nil {
		return err // do not work
	}
	if !d.Work {
		return fmt.Errorf("refused: %s", d.Reason)
	}
	return makeExport()
	// site:end front
}

var _ = export
