// Package rqlitecontract holds quota's adapter to atoom's rqlite driver to the contracts of quota.Counter, quota.Items and
// quota.Limits: it runs countertest.Run, countertest.RunItems and limitstest.Run (over quota.ItemLimits) against a running driver.
//
// The driver is a program of its own, `store-rqlite serve --socket PATH --rqlite-url URL --namespace durable`, over a running rqlited,
// and the test only dials its socket: QUOTA_RQLITE_STORE_SOCKET names it. Without it the test skips and says so, unless
// QUOTA_REQUIRE_RQLITE is set, which makes a missing socket a failure. `just test-rqlite` starts both programs. The package has no code
// and no dependency that the module does not have already.
//
// One driver serves one namespace, so every store that a contract asks for is the same store under a key prefix of its own.
package rqlitecontract
