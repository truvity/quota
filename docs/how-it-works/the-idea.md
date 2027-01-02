# Who asks whom, and where the count is

Your program asks quota before it does a piece of work, and quota counts it in your database.

**State: released.** It has not run in a Kubernetes cluster yet.

**The words.**

- A **meter** is a named thing that you count, such as `exports`.
- A **limit** is the highest count of a meter for one customer in one period, which is a day or a month. In the API and in code it is called `ceiling`.
- The **Plan** is a file that lists your meters and their default limits.

![A product asks its own quota-service before the work, which counts in the store through a driver. After the work the product reports the use to audit-receiver, which is planned, in front of audit's queue and audit-writer.](../architecture/overview.svg)

The yellow parts are quota's. The green parts belong to [audit](https://github.com/truvity/audit), a separate log of what was used; quota works without it. In the picture, "store" means your database.

1. **Before the work, your program asks `quota-service`.** It asks through a **thin client**: a small Go library that only sends the question and reads the answer.
2. **Your program does the work only after a yes.**
3. **After the work it may report the use to audit.** The part of audit that takes these reports in this picture, `audit-receiver`, is planned.

## Where the count is

- **In your database.** `quota-service` reaches it through a **store driver**, a small program beside it that speaks to one kind of database. The chart is made for PostgreSQL.
- **A customer's own limit is there too,** in a table that only `quota-service` writes. A customer without one gets the default of the Plan.
- **The service holds no count of its own.** So two copies cannot admit more than one copy would.

## One service for each product

The service runs beside your product, in Kubernetes, in at least two copies. Your program proves who it is with a **ServiceAccount token**, a short-lived token that Kubernetes gives to your pod, and must be on the service's list of callers. [Why there is no central server](why-one-for-each-product.md).

The decision behind this is the [record about the service](../decisions/0011-quota-service.md).

**Next:** [what happens to one question](one-question.md).
