// Package quota admits a paid or limited action before it runs. One call, Admit, adds the action's amount to the counter of
// (product, scope id, meter, period) in a single atomic write that refuses at a ceiling. The call consumes on attempt: there is no
// reservation and no refund, and a refusal is never metered (docs/decisions/0002).
//
// A Plan, a signed document per product, names the meters, the period and the ceiling of each, the scope the counter is kept for
// (customer or organization) and what to do when the counter store is unavailable (docs/decisions/0003). The counter store is a small
// interface, Counter, that atoom's store port serves through an adapter (docs/decisions/0004); Memory is the in-process one for tests.
//
// quota holds no price, plan name, balance or invoice. It is not billing (docs/decisions/0001).
package quota
