package quota_test

import (
	"testing"

	"github.com/truvity/quota"
	"github.com/truvity/quota/countertest"
	"github.com/truvity/quota/limitstest"
)

func TestMemoryContract(t *testing.T) {
	countertest.Run(t, func(*testing.T) quota.Counter { return quota.NewMemory() })
}

// Memory is also the Items of a product that keeps its limits beside its counters.
func TestMemoryItemsContract(t *testing.T) {
	countertest.RunItems(t, func(*testing.T) countertest.ItemCounter { return quota.NewMemory() })
}

func TestMemoryLimitsContract(t *testing.T) {
	limitstest.Run(t, func(*testing.T) quota.Limits { return quota.NewMemoryLimits() })
}

// ItemLimits over Memory: the compatibility path holds the same contract as a Limits of the product's own.
func TestItemLimitsContract(t *testing.T) {
	limitstest.Run(t, func(*testing.T) quota.Limits { return quota.ItemLimits(quota.NewMemory()) })
}
