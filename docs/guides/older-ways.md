# I use the library or the sidecar: what now?

What to do if you run quota as a library or a sidecar, and how to move to the service.

These are older ways to run quota. They work and are supported until their last user has moved, but no new program starts with them.

**State: released, and older.**

## What they are

| | What it is | Where a customer's limit is kept |
|---|---|---|
| The **library** | quota inside a program written in Go | in your own database |
| The **sidecar**, `quota-sidecar` | quota as a program in your pod, asked over a local socket | in the counters' store |

The normal way is [`quota-service`](../how-it-works/the-idea.md): a service of its own beside your product, asked over the network. The calls are the same five.

## How to move

Your counts carry on: the new service uses the same counters.

1. **Install the service** on the counters that you use today.
2. **Release your product so that it writes each limit to both places,** the old one and the service, and still reads its own.
3. **Copy the existing limits** into the service and compare. Write no limit during this short time. `quota-service copy-limits` copies from a sidecar's store, given a list of your customers; from your own database, set each one with `SetLimit`.
4. **Release your product with the [Go client](../reference/go-client.md).** Old and new copies may run side by side.
5. **Keep writing both** while you may want to go back. Going back is the previous version of your product.
6. **Stop the old writes** and take your product's access to the counters away.

Move one thing at a time: quota first or audit first, not both at once.

A product with no Kubernetes, such as a single function, has no move yet: running the same server inside the program is **planned**.

## Details

- [The plan of the move](../decisions/0011-quota-service.md#moving-a-product)
- [The library in a Go service](../integrating.md#with-the-library-an-older-way)
- [The sidecar: flags, variables and memory](../quota-block.md#hosting-the-block)
- [Install the service](install.md)
