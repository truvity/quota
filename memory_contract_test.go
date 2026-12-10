package quota_test

import (
	"testing"

	"github.com/truvity/quota"
	"github.com/truvity/quota/countertest"
)

func TestMemoryContract(t *testing.T) {
	countertest.Run(t, func(*testing.T) quota.Counter { return quota.NewMemory() })
}
