# Back up and restore the limits

How to back up and restore the table where `quota-service` keeps each customer's limit. The chart makes no backup.

## What to back up

| Schema (in the example) | What is in it | Lost, then what | Back it up? |
|---|---|---|---|
| `quota_limits` (`database.limits.schema`) | the customers' limits, and the marker of the product | no limit can be read: each meter's `fail` mode decides, so a `closed` meter refuses everybody | **Yes** |
| `quota_counters` (`database.counters.schema`) | what was counted in each period | every customer starts the period again from 0 | only if you cannot accept that |

**The backup of the limits must be restorable alone**, without taking your product's own data back with it. A restore of a whole database server to a point in time is not that, if the server also holds the product's data. A dump of the schema is.

## Back up

```sh
pg_dump -h <host> -U quota_owner -d shop_quota -n quota_limits -Fc -f quota_limits.dump
```

## Restore

Into a database that has the three roles of [the install page](install.md#1-create-the-database-roles-and-schemas). While the table is missing or has no marker, the store gives no answer: a question follows each meter's `fail` mode, so a meter that fails open lets work pass uncounted, and the other calls answer `unavailable`. Keep `limits.writeMarker` off.

1. If the schema is still there, drop it. This removes what is in it:

   ```sql
   DROP SCHEMA quota_limits CASCADE;
   ```

2. Restore, as a superuser or as `quota_owner`. The dump brings the schema's grants and default privileges with it:

   ```sh
   pg_restore -h <host> -U quota_owner -d shop_quota quota_limits.dump
   ```

3. **Set again the limits that changed after the backup.** They are lost. The restored marker makes the table look right, so the service believes what is in it: a limit written after the backup is the older one, or missing, and a missing limit means the Plan's default. A blocked customer is let in and a paying one is cut. A limit deleted after the backup is back. The program that writes limits sends the current limit of each such customer with `SetLimit`; if it cannot tell which changed, of every customer.

This was tried by hand once, on PostgreSQL 18 with `trust` sign-in: the marker, the grants and the default privileges came back, and the running driver needed no restart. No test repeats it. Try your own restore before you need it.

## With no backup

The limits are gone. Do not turn `limits.writeMarker` on just to make the errors stop.

1. If the schema went with the table, run [its SQL](install.md#1-create-the-database-roles-and-schemas) again.
2. Upgrade, so that the Job makes the empty table.
3. Write the marker once: upgrade with `--set limits.writeMarker=true`, then upgrade without it, as in [the install](install.md#4-install-and-write-the-marker).
4. Set every customer's limit again with `SetLimit`. Until a customer's limit is set, that customer gets the Plan's default.

**Next:** [check a release](check-a-release.md).
