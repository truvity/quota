// Package quota admits a paid or limited action before it runs. One call, Admit, adds the action's amount to the counter of
// (product, scope id, meter, period) in a single atomic write that refuses at a ceiling. The call consumes on attempt: there is no
// reservation and no refund, and a refusal is never metered (docs/decisions/0002).
//
// A Plan, a document per product that is trusted by its delivery path and is not signed, names the meters, the period and the default ceiling of each, the scope the counter is kept for
// (customer or organization) and what to do when the counter store is unavailable (docs/decisions/0003). The counter store is a small
// interface, Counter, that atoom's store port serves through the adapter in package atoomstore (docs/decisions/0004); Memory is the
// in-process one for tests, and package countertest holds any Counter to the contract.
//
// A customer's own limit (SetLimit, GetLimit, DeleteLimit) replaces the default ceiling when it is there. The limits are the product's
// data, in its own database, and quota reads and writes them through a second small interface that the product supplies, Limits;
// MemoryLimits is the in-process one for tests, package limitstest holds any Limits to the contract, and ItemLimits keeps limits
// beside the counters for a product that wants one store. Usage reads the standing of every meter of a customer for a product's admin panel, with approximate counters
// (docs/decisions/0006).
//
// The calls are also a contract, quota.v1alpha1.QuotaService, which package quotablock serves over this package and package conformance
// holds to the same rules (docs/quota-block.md, docs/decisions/0007). A Go product may call this package directly, or the block through
// its generated client; the Go API is the implementation of the block and is unchanged by it.
//
// quota holds no price, plan name, balance or invoice. It is not billing (docs/decisions/0001).
package quota
