# Why there is no central quota server

This page says why each product runs its own quota service, with no central server.

Each product runs its own `quota-service` on its own database, so that a fault reaches one product only.

**State: released.**

## Why not one server for all

- **One fault would stop every product.** A bad update or a full database would reach all paid work at once.
- **One table would hold the counts of all products,** and of all their customers.

So a `quota-service` serves exactly one product. It refuses to start with the Plans (the lists of what is counted) of two products.

## Why a service, and not a library inside your program

- A program with quota built in must be built and released again for each change of quota.
- A program in another language would need a second way to run quota.
- With a service, the database and its driver can be changed without touching your program.

## What it costs

- **One more network step and a token check** for every question. On one shared computer with PostgreSQL, on 2027-01-01, the middle time of a call was 3.8 ms through the service and 3.1 ms with the library. It has not been measured in a cluster.
- **One more service to run:** at least two copies, each with two store drivers beside it, one for the counts and one for the limits.
- **When both copies are down,** work is refused or runs without a limit, [as you wrote down](when-something-fails.md).

The reasons, and the ways that were not taken, are in the [record about the service](../decisions/0011-quota-service.md) and the [record about purpose and scope](../decisions/0001-purpose-scope-and-neighbours.md).
