// Package quota admits a paid or limited action before it runs. One call, Admit, adds the action's amount to the counter of
// (product, scope id, meter, period) in a single atomic write that refuses at a ceiling. The call consumes on attempt: there is no
// reservation and no refund, and a refusal is never metered (docs/decisions/0002).
//
// A Plan, a signed document per product, names the meters, the period and the default ceiling of each, the scope the counter is kept for
// (customer or organization) and what to do when the counter store is unavailable (docs/decisions/0003). The counter store is a small
// interface, Counter, that atoom's store port serves through the adapter in package atoomstore (docs/decisions/0004); Memory is the
// in-process one for tests, and package countertest holds any Counter to the contract.
//
// A customer's own limit is stored beside its counters (SetLimit, GetLimit, DeleteLimit) and replaces the default ceiling when it is
// there; Usage reads the standing of every meter of a customer for a product's admin panel, with approximate counters
// (docs/decisions/0006).
//
// quota holds no price, plan name, balance or invoice. It is not billing (docs/decisions/0001).
package quota
