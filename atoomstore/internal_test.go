package atoomstore

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"

	storev1alpha1 "github.com/truvity/atoom/store/gen/atoom/store/v1alpha1"
	"github.com/truvity/atoom/store/gen/atoom/store/v1alpha1/storev1alpha1connect"
)

// panicClient fails the test on any call: a request that the rule refuses must never reach the store.
type panicClient struct {
	storev1alpha1connect.ItemServiceClient
	t *testing.T
}

func (p panicClient) Transact(context.Context, *connect.Request[storev1alpha1.TransactRequest]) (*connect.Response[storev1alpha1.TransactResponse], error) {
	p.t.Fatal("a request that breaks the rule was sent")
	return nil, nil
}

// TestTransactRefusesARequestThatBreaksTheRule is the belt over the braces: whatever a later change builds, transact does not send a
// condition, and does not send other than one write.
func TestTransactRefusesARequestThatBreaksTheRule(t *testing.T) {
	s := &Store{client: panicClient{t: t}}
	key := []byte("k")
	for name, req := range map[string]*storev1alpha1.TransactRequest{
		"a condition":  {Conditions: []*storev1alpha1.Condition{{Key: key, Expect: &storev1alpha1.Condition_Absent{Absent: true}}}, Puts: []*storev1alpha1.Put{{Key: key}}},
		"two writes":   {Puts: []*storev1alpha1.Put{{Key: key}}, Deletes: []*storev1alpha1.Delete{{Key: []byte("j")}}},
		"no write":     {},
		"a lone check": {Conditions: []*storev1alpha1.Condition{{Key: key, Expect: &storev1alpha1.Condition_Version{Version: 1}}}},
	} {
		err := s.transact(context.Background(), "test", req)
		if err == nil || !strings.Contains(err.Error(), "never sent") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
