package atoomstore_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"

	"github.com/truvity/quota"
	"github.com/truvity/quota/conformance"
	"github.com/truvity/quota/quotablock"
)

// TestKit runs the kit of the quota block through the block's Connect handler in-process, over the adapter and the in-process fake of
// the store port, and then holds every request the adapter sent to the rule of record 0004: no condition on any Transact, and exactly
// one write. The outage cases take the fake itself down, so the adapter meets a store port that answers with an error.
func TestKit(t *testing.T) {
	f := newFakeStore()
	s, rec := newAdapter(t, f)
	if err := s.Check(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, err := quotablock.New(quotablock.Options{Counter: s, Limits: quota.ItemLimits(s), Plans: conformance.Plans(), Rules: conformance.Rules()})
	if err != nil {
		t.Fatal(err)
	}
	client, stop := b.InProcess()
	defer stop()

	var out bytes.Buffer
	target := conformance.Target{Client: client, Outage: func(down bool) {
		if down {
			f.setDown(connect.NewError(connect.CodeUnavailable, errors.New("the fake is down")))
			return
		}
		f.setDown(nil)
	}}
	res, err := conformance.Run(context.Background(), target, &out)
	t.Log("\n" + out.String())
	if err != nil {
		t.Fatal(err)
	}
	if res.Skipped != 0 || res.OK != res.Cases {
		t.Fatalf("the kit ran %d cases, %d ok, %d skipped: every case must run", res.Cases, res.OK, res.Skipped)
	}

	rec.assertRule(t)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.transact) == 0 || len(rec.adds) == 0 {
		t.Fatalf("the kit sent %d Transact and %d Add: the rule was not exercised", len(rec.transact), len(rec.adds))
	}
}
