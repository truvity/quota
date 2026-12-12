// Package atoomstore serves quota's Counter from atoom's store port (github.com/truvity/atoom/store, tag v0.17.0): the counters of one
// product's table, through the generated Connect client of atoom.store.v1alpha1.ItemService. It is the adapter of docs/decisions/0004.
// A customer's limits are not counters and are the product's own data (docs/decisions/0006, amended 2026-12-11), so a Store is a
// Counter and needs nothing else. It also serves quota.Items, so that a product that wants its limits beside its counters can have
// them: quota.ItemLimits(store) is the Limits over it, and it needs DeleteItem on a DynamoDB table (docs/decisions/0004).
//
// The mapping, one store call for each call:
//
//	Counter.Add        ItemService.Add     (key, delta, ceiling, expires_at, idempotency_key)
//	Counter.Get        ItemService.Get     (the item's counter; not_found is "no live counter")
//	Items.GetItem      ItemService.Get     (the item's value; not_found is "no item")
//	Items.PutItem      ItemService.Transact with exactly one put and no condition
//	Items.DeleteItem   ItemService.Transact with exactly one delete and no condition
//
// The adapter never sends a Transact that carries a condition, and never one with more than one write. A condition on a key that has
// not been written is, in atoom's DynamoDB driver, a ConditionCheck of a transaction, which needs the action dynamodb:ConditionCheckItem
// on the table, and the role of a product over its table does not hold it (docs/decisions/0004: GetItem, BatchGetItem, UpdateItem
// and PutItem, and DeleteItem only for limits kept in the table). One put or one delete with no condition is a single conditional PutItem or DeleteItem of the driver, not a transaction.
// The rule is enforced in the code (Store.transact refuses a request that breaks it) and by a test that records every request.
//
// Errors follow the contract of quota.Counter: a refusal at the ceiling (resource_exhausted, reason ceiling) is quota.ErrCeiling; a
// call that breaks the contract, whether the adapter finds it before the call or the store refuses it as invalid_argument, wraps
// quota.ErrInvalid; any other error means the store did not answer, and quota.Admit applies the meter's fail mode to it.
package atoomstore
