// Package quotablock is the quota block (docs/quota-block.md, docs/decisions/0007): the Connect service quota.v1alpha1.QuotaService served
// over the Go implementation in package quota, so that quota is a contract with a kit (package conformance) and not only a library, as
// atoom's record 0008 makes a block.
//
// The package is a thin mapping. The implementation, the Plan, the idempotency rule and the fail modes stay in package quota; this
// package turns a request message into the call of the same name, asks the host's rules first, and turns the answer or the error back
// into a message or a Connect error with the Refusal detail. It reads and writes no store itself: the host passes in the Counter (atoom's
// store port through package atoomstore, or quota.Memory), the Limits (the product's own store of its customers' limits, or
// quota.MemoryLimits) and the Plan, and supplies the rules.
//
// The host mounts Handler on a socket, or calls InProcess for the generated client over an in-memory transport (atoom's record 0009):
//
//	b, err := quotablock.New(quotablock.Options{Counter: counter, Limits: limits, Plans: plans, Rules: myRules})
//	client, stop := b.InProcess()
//	defer stop()
//	res, err := client.Admit(ctx, connect.NewRequest(&quotav1alpha1.AdmitRequest{...}))
//
// New Go hosts call the block through InProcess. Package quota stays public until the block moves into atoom (docs/decisions/0007), and
// calling it directly is not the block and asks no rules; after the move it is not public. A host with several callers binds each to its
// products in its rules with BindProducts.
package quotablock
