package rqlitecontract_test

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"atoom.id/common/call"
	"atoom.id/socket"
	"atoom.id/store/gen/atoom/store/v1alpha1/storev1alpha1connect"

	"github.com/truvity/quota"
	"github.com/truvity/quota/atoomstore"
	"github.com/truvity/quota/countertest"
	"github.com/truvity/quota/limitstest"
)

const (
	// socketEnv names the UNIX socket of a running store-rqlite.
	socketEnv = "QUOTA_RQLITE_STORE_SOCKET"
	// requireEnv, when set to anything, makes a missing driver a failure and not a skip.
	requireEnv = "QUOTA_REQUIRE_RQLITE"
)

var (
	// run tells this run's keys from those of an earlier run over the same database.
	run = fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	seq atomic.Int64
)

// openStore returns the adapter over the driver's socket, or skips (or fails, when the run requires rqlite).
func openStore(t *testing.T) *atoomstore.Store {
	t.Helper()
	path := os.Getenv(socketEnv)
	if path == "" {
		if os.Getenv(requireEnv) != "" {
			t.Fatalf("%s is not set and %s requires an rqlite driver", socketEnv, requireEnv)
		}
		t.Skipf("SKIP: %s is not set: no rqlite driver to run the adapter's contract against (`just test-rqlite` starts one)", socketEnv)
	}
	client := storev1alpha1connect.NewItemServiceClient(socket.Client(path), "http://store", call.ClientOptions()...)
	store, err := atoomstore.New(client)
	if err != nil {
		t.Fatalf("the adapter: %v", err)
	}
	if err := store.Check(context.Background()); err != nil {
		t.Fatalf("Check: %v", err)
	}
	return store
}

// prefixed is an empty store as a contract asks for it: the one store under a key prefix of its own. An empty key stays empty, so that
// the contract still sees it refused.
type prefixed struct {
	store  *atoomstore.Store
	prefix string
}

func newPrefixed(store *atoomstore.Store) prefixed {
	return prefixed{store: store, prefix: fmt.Sprintf("contract/%s-%d/", run, seq.Add(1))}
}

func (p prefixed) key(k string) string {
	if k == "" {
		return ""
	}
	return p.prefix + k
}

func (p prefixed) Add(ctx context.Context, key string, delta, ceiling int64, expiresAt time.Time, idemKey string) (quota.AddResult, error) {
	return p.store.Add(ctx, p.key(key), delta, ceiling, expiresAt, idemKey)
}

func (p prefixed) Get(ctx context.Context, key string) (int64, bool, error) {
	return p.store.Get(ctx, p.key(key))
}

func (p prefixed) PutItem(ctx context.Context, key string, value []byte) error {
	return p.store.PutItem(ctx, p.key(key), value)
}

func (p prefixed) GetItem(ctx context.Context, key string) ([]byte, bool, error) {
	return p.store.GetItem(ctx, p.key(key))
}

func (p prefixed) DeleteItem(ctx context.Context, key string) error {
	return p.store.DeleteItem(ctx, p.key(key))
}

// TestContract runs the counter's contract that quota.Memory passes, against the rqlite driver.
func TestContract(t *testing.T) {
	store := openStore(t)
	countertest.Run(t, func(*testing.T) quota.Counter { return newPrefixed(store) })
}

// TestItems runs the contract of the store's items, which ItemLimits turns into Limits.
func TestItems(t *testing.T) {
	store := openStore(t)
	countertest.RunItems(t, func(*testing.T) countertest.ItemCounter { return newPrefixed(store) })
}

// TestItemLimits runs the contract of Limits over quota.ItemLimits: a product's limits kept beside its counters.
func TestItemLimits(t *testing.T) {
	store := openStore(t)
	limitstest.Run(t, func(*testing.T) quota.Limits { return quota.ItemLimits(newPrefixed(store)) })
}
