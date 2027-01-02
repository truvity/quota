# Ask before the action: may this customer still do it?

quota counts each customer's usage against a limit before the work is done. It runs beside your product, and your program asks it with a small Go library.

![Your program asks quota-service, which reads the customer's limit and adds one to the count in your database, then answers yes or no.](architecture/front.svg)

These pages are also [a site](https://truvity.github.io/quota/). On GitHub, start here:

- [Install it](guides/install.md) and [connect a product](guides/connect.md).
- [Examples](examples/admitted.md), with their output.
- [How it works](how-it-works/the-idea.md).
- [The Plan](reference/plan.md): what you count, and the default limits.
- [When not to use it](when-not.md).
- [The changelog](../CHANGELOG.md).
