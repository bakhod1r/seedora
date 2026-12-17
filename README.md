<p align="center">
  <img src="assets/logo.png" alt="Seedora" width="200" height="200">
</p>

<h1 align="center">Seedora</h1>

<p align="center">
  Schema-aware database seeding with a UI. Point it at a database, pick a generator per column, get realistic rows.
</p>

<p align="center">
  <a href="https://bakhod1r.github.io/seedora"><strong>Live demo</strong></a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="#how-it-works">How it works</a> ·
  <a href="#configuration">Configuration</a> ·
  <a href="#cli-reference">CLI</a> ·
  <a href="#contributing">Contributing</a>
</p>

<p align="center">
  <img src="https://img.shields.io/github/v/release/bakhod1r/seedora?color=2f6f4e" alt="Release">
  <img src="https://img.shields.io/badge/go-1.26%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.26+">
  <img src="https://img.shields.io/badge/engines-6%20tested%20%C2%B7%2017%20more%20written-2f6f4e" alt="Databases">
  <img src="https://img.shields.io/badge/license-MIT-blue" alt="License">
</p>

---

> **Status: early.** Six engines are tested end to end in CI — PostgreSQL,
> MySQL/MariaDB, SQLite, CockroachDB, YugabyteDB and TiDB — covering
> introspection, the mapping UI, `seedora.yaml`, and seeding at six figures of
> rows. Seventeen more drivers are written and compile but have not been run
> against a live server. [Supported databases](#supported-databases) says which
> is which, and does not blur the two.

## Overview

Seedora fills empty databases with data that looks real. It connects to your database, introspects the schema, infers a sensible generator for every column, and presents the result as an editable mapping in a browser UI. You adjust what you disagree with, choose row counts, and run — foreign keys, unique constraints, and insertion order are handled for you.

The target is concrete: **an empty instance to 100,000 realistic rows in under two minutes, without writing SQL or application code.**

Seedora is a single Go binary with the UI embedded. There is no runtime to install, no `node_modules`, and nothing to add to your project's dependency tree.

## Why

Seeding is a problem most teams solve twice, badly. The first solution is a hand-written seed script, which drifts out of sync the moment someone adds a column and fails loudly in CI weeks later. The second is a sanitised production dump, which is slow to produce, awkward to share, and a compliance liability the day it leaks.

Seedora takes a third position: the schema is already a complete description of what the data should look like, so it should be the configuration. Column names and types carry most of the intent — `email` is an email, `created_at` is a timestamp, `user_id` references `users` — and Seedora reads that intent directly instead of asking you to restate it in code.

## Quick start

Install:

```bash
go install github.com/bakhod1r/seedora/cmd/seedora@latest
```

Run:

```bash
seedora --dsn "postgres://user:pass@localhost:5432/myapp_dev"
```

Seedora opens the mapping UI on `http://localhost:7777`. Review the generators it proposed, set a row count per table, and click **Seed**.

No database to hand? SQLite needs nothing installed:

```bash
make demo && make dev
```

Four other ways to get it:

```bash
# The install script: works out the platform, verifies the checksum, and
# installs to ~/.local/bin (SEEDORA_BIN_DIR to change that).
curl -fsSL https://raw.githubusercontent.com/bakhod1r/seedora/main/install.sh | sh

# Homebrew, once the tap is set up.
brew install bakhod1r/tap/seedora

# The container image. The UI binds to 0.0.0.0 inside it — see below.
docker run --rm -p 7777:7777 -e SEEDORA_DSN="postgres://…" ghcr.io/bakhod1r/seedora

# Or build it.
make build
```

The install script refuses to install anything it cannot check against the release's `checksums.txt`, and it never reaches for `sudo`: if the target directory needs privileges it says so and stops rather than escalating inside a pipe from the internet.

The image carries the standard engine set. `--build-arg TAGS=warehouse` (or `enterprise`, `nosql`, `all`) builds another, the same way the binary's engine set is chosen. Its `CMD` passes `--host 0.0.0.0`, because a UI bound to loopback inside a container is a UI nothing can reach — which also relaxes the origin guard's `Host` check, so publish the port only where the container boundary is what keeps the page private.

## How it works

### 1. Connect

Seedora accepts a standard connection string:

```
postgres://user:pass@localhost:5432/myapp_dev
mysql://user:pass@localhost:3306/myapp_dev
./dev.db
```

MySQL also accepts the form its own client library uses,
`user:pass@tcp(127.0.0.1:3306)/myapp_dev`, and `mariadb://` is the same driver.

Credentials are read from the DSN, the `SEEDORA_DSN` environment variable, a file named by `SEEDORA_DSN_FILE` (for a Docker or Kubernetes secret mount), a `.env` file, or the UI's connect screen.

They are never written to `seedora.yaml` — not by convention but by construction, since the format has nowhere to put one. A connection entered in the UI can be remembered for next time; that list lives under your user config directory with `0600` permissions, outside the repository, and the password is only stored if you tick the box that says so.

Variable expansion is deliberately not applied to the DSN. A password is not shell syntax, and expanding `$ecret123` would quietly hand the driver an empty string.

### 2. Scan

Seedora introspects the live schema: tables, columns, data types, nullability, defaults, primary keys, unique constraints, enums, and foreign keys. Views, generated columns, and partitions of a partitioned table are read but never seeded — none of them is a thing you insert rows into.

Dragging one column onto another points the first at the second — a mapping change, filled from the parent's keys at run time. Dragging a key onto another table's **card** asks which relationship it is — one-to-many, one-to-one, or many-to-many — and then adds what that answer needs: a foreign key column (`users.id` dropped on `orders` proposes `orders.user_id REFERENCES users(id)`), the same column with a unique constraint, or a join table holding one key from each side as its composite primary key, and drawing between two existing columns offers to add the database's own constraint. Both are schema changes and both go through the SQL dialog first; SQLite has no `ALTER TABLE ADD CONSTRAINT`, so there the constraint is refused with the reason and the mapping still works.

Reading a schema from `.sql` files instead of a live database works too, which is what `--migrations` is for:

```bash
seedora run --dsn "$DATABASE_URL" --migrations ./db/migrations --rows 500
```

Seedora reads the directory in filename order, replays the `CREATE TABLE`, `ALTER TABLE ADD/DROP COLUMN`, and `DROP TABLE` statements in it, and compares the result with the live database. Tables the database is missing are created; tables it already has are left alone. Down migrations are skipped — a separate `.down.sql` file, a `down/` directory, or the half of a file after `-- +goose Down` or `-- migrate:down`.

This is not a migration runner: it records nothing in your migration tool's table, runs nothing in reverse, and alters no table that already exists. It exists so a fresh checkout, or a branch that adds three tables, can be seeded without running the project's migration tool first.

In the UI, `--migrations` scans on load and draws the missing tables as drafts, so the SQL is reviewed in the same dialog every other schema edit goes through before it runs. **Import** does the same for a single `.sql` file you paste or drop in.

### 3. Map

Every column is assigned a generator, inferred from its name and type. The inference is deliberately conservative: a confident match is applied, an ambiguous one is flagged for you to confirm.

| Column | Detected type | Generator | Options |
| --- | --- | --- | --- |
| `users.first_name` | `varchar(50)` | `firstname` | Locale `en_US`, max 50 |
| `users.email` | `varchar(255)` | `email` | Unique |
| `users.created_at` | `timestamptz` | `time` | |
| `users.is_active` | `boolean` | `bool` | `true_weight: 0.85` |
| `users.city` | `varchar(60)` | `city` | `null_rate: 0.05` |
| `orders.user_id` | `bigint` (FK) | `foreign_key` | References `users.id` |
| `orders.status` | `order_status` | `enum` | Values read from the enum type |
| `orders.total` | `numeric(10,2)` | `amount` | `min: 0, max: 99999999` |
| `orders.id` | `bigserial` (PK) | `default` | Skipped — the database assigns it |

Available generators cover names, emails, usernames, phone numbers, addresses, companies, URLs, lorem text, integers and decimals with ranges, dates and timestamps, weighted booleans, UUIDs, enum picks, sequential counters, financial and vehicle identifiers, values drawn from a list you paste in, a fixed constant, and an explicit null option for nullable columns — around a hundred in the picker, drawn from [synth](https://github.com/bakhod1r/synth).

Inference is conservative about what it claims. A column named `email` is an email and is marked confident. A column named `name` gets a person's name because that is the common case, but it is flagged rather than trusted — on a `products` table it is wrong, and nothing in the catalog says which kind of table this is. `seedora scan` reports the count of flagged columns, and the UI puts a marker on each one.

The picker shows every generator, with the ones matching the column's type first. Nothing is hidden: a deliberate mismatch is a legitimate choice.

Click **Preview** on any table to generate a few rows and see what the current mapping actually produces. It writes nothing.

Undo takes back the last plan edit — a generator, a row count, a reference you drew, a column you reordered — with `Cmd-Z` or `Ctrl-Z`, and `Shift` reverses that. It goes through the server like any other change, so the file on disk and the page never disagree about what the plan is.

It covers plan edits and nothing else, which is a decision rather than a gap. A schema change is reviewed as SQL and applied in a transaction, so the place to change your mind about one is the dialog that shows you the statements — undoing an applied `DROP TABLE` would mean this tool inventing a table it never saw. The diagram's layout has **Tidy up**, which recomputes it from the foreign keys. And connecting to another database clears the history, because a stored plan describes tables the new database may not have.

### 4. Seed

Tables are topologically sorted so parents are inserted before children, and child rows draw their foreign keys from the parent IDs actually written in the same run. Unique columns are backed by a collision-checked pool rather than retried at random: a collision is repaired from the row's index, which no other row shares, so a 100k-row unique email column does not degrade as it fills.

Values are clamped to what the column will actually hold, so a `varchar(30)` never receives 31 characters and a `numeric(10,2)` never overflows its precision. A generator knows what an email looks like; only the catalog knows how wide this particular column is.

Everything runs inside a single transaction. A failure halfway through — or a Ctrl-C — leaves the database exactly as it was.

## Configuration

Any mapping can be saved as `seedora.yaml` and committed alongside your code:

```yaml
version: 1
locale: en_US

tables:
  users:
    rows: 10000
    columns:
      id:         { generator: default, skip: true }
      email:      { generator: email, unique: true, max: 255 }
      first_name: { generator: firstname, max: 50 }
      city:       { generator: city, max: 60, null_rate: 0.05 }
      is_active:  { generator: bool, true_weight: 0.85 }
      created_at: { generator: time }

  orders:
    rows: 100000
    columns:
      id:      { generator: default, skip: true }
      user_id: { generator: foreign_key, references: users.id }
      status:  { generator: enum, values: [pending, paid, shipped] }
      total:   { generator: amount, min: 5, max: 2500 }
```

`seedora scan` writes exactly this file, so the fastest way to see the format is to run it against your own schema.

Replay it anywhere — a teammate's machine, a CI job, an ephemeral preview environment:

```bash
seedora run --config seedora.yaml --dsn "$DATABASE_URL"
```

Re-scanning a database that already has a config preserves your overrides and prompts only for columns it has not seen before. Pass `--seed 42` to make generated data deterministic across runs, which is what you want when tests assert on specific rows.

## CLI reference

| Command | Description |
| --- | --- |
| `seedora` | Start the UI and open the connect screen |
| `seedora run --config <file>` | Run a saved config headlessly, no UI |
| `seedora scan --dsn <dsn> -o <file>` | Introspect a schema and write a starter config |
| `seedora validate --config <file>` | Check a config against the live schema |
| `seedora dump` | Generate the same rows into files instead of the database |
| `seedora version` | Print version and build info |

Common flags:

| Flag | Description |
| --- | --- |
| `--dsn <string>` | Connection string; falls back to `SEEDORA_DSN` |
| `--rows <n>` | Override the row count for every table |
| `--seed <n>` | Fix the random seed for reproducible output |
| `--truncate` | Truncate target tables before seeding |
| `--append` | Add rows to tables that already have some; nothing is emptied |
| `--append-unique-cap <n>` | Existing values `--append` holds in memory per unique text column |
| `--tx-per-table` | Commit after each table instead of wrapping the whole run in one transaction |
| `--dry-run` | Generate and validate without writing |
| `--migrations <path>` | Migration directory or `.sql` file; tables in it the database lacks are created first |
| `--port <n>` | UI port (default `7777`) |
| `--host <addr>` | UI bind address (default `127.0.0.1`) |
| `-o <path>` | Where to write: the config (`scan`) or the directory (`dump`) |
| `--format <name>` | `dump` file format: `csv`, `json`, or `sql` (default `csv`) |
| `--batch <n>` | Rows generated per unit of work (default `5000`) |
| `--locale <name>` | Generator locale (default `en_US`) |
| `--quiet` | Suppress the progress line |
| `--i-know-what-im-doing` | Bypass the production-target guard |

Every flag has an environment variable — `SEEDORA_DSN`, `SEEDORA_ROWS`, `SEEDORA_SEED`, and so on. `seedora --help` prints the full list.

### Writing files instead of rows

`seedora dump` runs the same generation and writes the result to files:

```bash
seedora dump --format csv -o ./fixtures --rows 500
```

One file per table, named after it, in `csv`, `json`, or `sql`. It is the same run — the same plan, the same insertion order, the same foreign keys and uniqueness — with only the destination changed, so a fixture is by construction the data seeding would have produced. The same `--seed` produces byte-identical files, which is what makes one worth committing.

The schema still comes from a real database, because the schema is what every generator is inferred from. Nothing is written to it: the run reads the catalog, generates, and rolls back.

Three things the files get right that a naive dump would not. Foreign keys point at rows in the fixture rather than at rows in your development database, so a child loaded next to its parent resolves. A primary key the database would have assigned is assigned by the export instead, counting from one, because a file has no sequence to fall back on. And a `DECIMAL(10,2)` is written with two decimal places rather than a binary float's worth, so the file holds what the column would have held.

The files are listed in the order they were written, which is parents before children — the order they have to be loaded back in.

### Appending to a table that already has rows

By default a run assumes the tables are empty, and a second run into the same table fails on the first unique column it collides with. `--append` is the flag for topping a database up instead:

```bash
seedora run --append --rows 5000
```

Nothing is emptied — not even a table `seedora.yaml` asks to truncate, because that setting describes a run that starts from empty. Every unique column is read back before the first row is generated, so the new rows are unique against the ones already there, and an integer collision is repaired by counting on past the largest value the column holds rather than from the row index. Foreign keys already draw from the parent rows present at the time of the run, so appended children point at parents from either run.

An integer column is not read back at all: uniqueness against one needs a single number, since everything above the existing maximum is free, so the counter starts there and the values stay on disk. A UUID column is not read either — a repaired value is a fresh one, and the chance of it colliding is smaller than the chance of the hardware getting it wrong. That leaves text, where the existing values genuinely are the constraint. Those are held in memory, capped at ten million per column, and a column past the cap is refused rather than half-read; `--append-unique-cap` raises it where the memory is available.

Two limits, both deliberate. `--append` and `--truncate` are refused together: they say opposite things about the rows already in the table. And a join table — one whose primary key is a pair of foreign keys — is refused, because its uniqueness is over the pair and the pairs already stored cannot be read back a column at a time; seed it in one run, or set `rows: 0` for it.

In the UI, **Import YAML** loads a `seedora.yaml` into the running session and **Export** downloads the current mapping. An import is merged against the schema you are connected to: choices for columns that still exist are kept, new columns get a proposal, and columns the database no longer has are dropped. A config that does not fit is reported in full and not applied.

### Checking a plan without keeping the rows

`--dry-run` writes every row into the transaction and then rolls the transaction back. That is deliberate, and it is what makes the flag worth running: a CHECK constraint, a partial unique index, a foreign key and the encoding of a value into its column's type are all enforced by the database and by nothing else, so a dry run that stops at generation reports success and has checked none of them.

Nothing is kept — the transaction is undone, including any truncation the plan asked for. On an engine that commits as it writes, where a rollback would undo nothing, the dry run generates and stops instead of seeding the database by accident, and the output says which of the two it did.

### Constraints the catalog carries

Seeding a schema means satisfying it, and most of what a schema demands is not in the column list.

**CHECK constraints are read.** A single-column regex — `CHECK (nickname ~ '^[a-zA-Z0-9_]{3,30}$')` — becomes the column's generator, because the constraint is a more complete definition of the value than any name-based guess. Values are generated from the expression itself, so a pattern Seedora has never seen works the same as one it has. Everything wider than one column is a statement about a combination — "phone and its country code are both set or both null" — and no per-column generator can promise it. Those are named by `seedora scan` and `seedora validate`, before a run, rather than arriving as a rejected batch minutes into one.

**Partial and expression unique indexes count.** A unique index with a `WHERE` clause constrains fewer rows than a total one, so generating every value distinct satisfies it. An index over `lower(nickname)` constrains the folded value, which raw distinctness does not deliver: `Bob` and `bob` are two values and one key, and uniqueness is enforced on the key.

**The soft-delete stamp is left alone.** When every partial index on a table reads `WHERE deleted_at IS NULL`, a row with a value in `deleted_at` is a row no index covers. Treated as an ordinary nullable column it would get a sprinkle of values, the load would succeed, every constraint would hold, and the dataset would quietly stop measuring the thing it was built to measure. A column every predicate requires to be NULL is written NULL.

### Very large runs

A run is one transaction by default: a failure anywhere leaves the database exactly as it was. That stops being the right trade somewhere past a few tens of millions of rows, where one transaction grows the WAL without bound, holds off autovacuum for the duration, and turns a failure in the last table into a rollback of everything before it. `--tx-per-table` commits each table as it finishes, trading all-or-nothing for a run that can be continued with `--append`.

Two other things that only show up at that size. A sequence can start where the schema starts — `start: 800000001000` for an id space that is not Seedora's to choose. And a unique foreign key is seeded as the one-to-one it is: parents are handed out in order rather than drawn at random, so every child has its own parent instead of one parent collecting five and most collecting none. More children than parents is refused at planning time.

## Performance

The design rule is that the database should never wait on Seedora.

Generation runs on a worker pool sized to the machine, ahead of the writer, feeding rows into a single bulk write per table — one `COPY` for the whole table on Postgres, however many rows it holds. The server parses one statement and then only takes bytes off the wire. Finished batches are re-ordered by index before they are written, so the parallelism costs nothing in reproducibility: the same `--seed` produces byte-identical data whatever the workers happened to do.

Measured on an Apple M4 Pro, Go 1.26, two tables, ten and five columns, one foreign key, one unique email column. Reproduce with `go test ./benchmarks/ -bench . -benchtime 3s`:

| | rows/second |
| --- | --- |
| Generation alone, 100k rows | ~1,150,000 |
| Generation alone, 10k rows | ~430,000 |
| Generation alone, 1k rows | ~220,000 |
| PostgreSQL 16 via `COPY`, over Docker's network stack | ~244,000 |
| SQLite, pure-Go driver | ~24,000 |

Two things to read out of that, both covered at more length in [`benchmarks/README.md`](benchmarks/README.md).

The rate climbs with the row count because a run's fixed cost — compiling the spec, opening the transaction, reading parent keys — is paid once. Below a few thousand rows it is most of the wall clock, and no amount of generator tuning shows up.

At scale, generation is roughly four times faster than `COPY` and fifty times faster than SQLite, which is the intended shape: the bottleneck should be the engine, not us. A slower machine moves every row in the table down together and leaves the ratios where they are.

Clicking a relationship's cardinality marker asks what it should be — one-to-many or one-to-one — and changes it. One-to-one is a mapping change first: the seeder gives each parent exactly one child, and a run asking for more children than there are parents is refused with the arithmetic. It then offers the unique index that makes the database enforce it.

A join table seeds like any other: its key pairs are assigned from the parent pools rather than drawn, so they are distinct by construction and spread over the parents, and a run asking for more rows than there are possible pairs is refused before it writes anything.

Dropping non-essential indexes before a large run and rebuilding afterwards still helps, and Seedora names the ones it would apply to. A run of 100,000 rows or more into a table with secondary indexes prints them, with the `DROP` and the `CREATE` that puts each back — the `CREATE` being the engine's own spelling, not a reconstruction, on the engines whose catalog can produce one. The seed dialog says the same thing.

It stops there on purpose. A unique index is never named, because the run relies on it to catch a collision, and neither is a primary key. And nothing is dropped: an index Seedora did not create is not Seedora's to remove — the rebuild can cost more than the load it saved, a concurrent reader may be depending on it, and on several engines a dropped index cannot be recovered from anything this tool holds.

## Supported databases

Each driver implements the same interface — introspect, plan, bulk-insert — so a table mapping written for one engine transfers to another with only type-specific generators changing.

There are two claims below and they are not the same one. **Tested** means a container runs the end-to-end suite against that engine in CI on every push: introspect a real catalog, seed it, read the rows back, and check that the unique columns are unique and the foreign keys point at rows that exist. **Written** means the driver exists and compiles and nothing has run it against a live server.

**Tested**

| Engine | Versions | Bulk path |
| --- | --- | --- |
| PostgreSQL | 12+ | `COPY` |
| MySQL / MariaDB | 8.0+ / 10.5+ | Prepared chunked multi-row `INSERT` |
| SQLite | 3.35+ | Prepared chunked `INSERT` |
| SQL Server | 2022 | TDS bulk copy |
| CockroachDB | 24.3 | `COPY`, via the Postgres driver |
| YugabyteDB | 2.25 | `COPY`, via the Postgres driver |
| TiDB | 8.5 | chunked `INSERT`, via the MySQL driver |
| ClickHouse | 24.8 | Native-protocol batch |
| Trino | 483 | Multi-row `INSERT … VALUES` |
| MongoDB | 7 | Batched `InsertMany` |
| Cassandra / ScyllaDB | 5.0 | Concurrent prepared `INSERT` |
| Elasticsearch | 8.15 | `_bulk` |
| Neo4j | 5 | `UNWIND` batch `CREATE` |
| DynamoDB | emulator | `BatchWriteItem` |
| Redis | 7 | Pipelined `HSET` |
| Firebird | 5.0 | Prepared `INSERT`, one row per execution |
| Oracle | 23 Free | Array-bound `INSERT` |

SQL Server is tested against the 2022 image — the version in the table is the one CI runs, not the oldest the driver would work against — and is the first engine outside the Postgres and MySQL families to run the suite. It needed no change to `db.Driver`, and its own driver already carried the three concessions the engine demands: `DELETE` rather than `TRUNCATE`, since SQL Server refuses to truncate a table any foreign key points at; `DBCC CHECKIDENT … RESEED` after it, so the same `--seed` reproduces the same ids; and the catalog read from `sys.*` rather than `information_schema`, which does not say which columns are identity or computed.

The three wire-compatible engines have no driver of their own: they speak a wire protocol Seedora already drives. Getting them green took no new driver code but did take two fixes to the Postgres driver, which is the argument for testing rather than assuming. CockroachDB reports `relispartition` as NULL, and the catalog query filtered on `NOT c.relispartition` — `NOT NULL` is NULL, so introspection returned no tables at all. YugabyteDB cannot truncate the same relation twice inside one transaction, which Seedora did routinely whenever a plan covered both a parent and its child; truncates are now one batched statement.

Aurora accepts the same DSNs and cannot be containerised, so it stays untested.

ClickHouse is tested differently from the rest, because the suite the others run is written around foreign keys and a transaction that unwinds and ClickHouse has neither. Its tests are the driver's own: the types no other engine has (an inline `Enum8`, `LowCardinality`, a `MATERIALIZED` column that rejects a write, `FixedString` with a default), a full `seed.Run` against a live server, and the `Rollback` that cannot do what its name says — it must return an error naming the rows already written, and now something checks that it does. Running them found a real bug: a generated float into a `Decimal(10,2)` column failed the entire batch, because the native protocol has no float-to-decimal conversion. That is every money column in every schema, and it is fixed.

Trino is tested the same way and against the `memory` catalog, because what a Trino statement may do is the connector's answer rather than Trino's: the stock image ships nothing writable, so the test coordinator is given a catalog that is. Its driver needed no fix. Two things it already got right are now checked rather than asserted — `Rollback` returns an error naming the rows that are already permanent (the Go client refuses `Begin` outright, so every statement is its own committed unit), and a `DELETE` the connector will not do fails with an error that points at the connector instead of a bare SQL message.

MongoDB is tested against both deployments it behaves differently on: a standalone, which has no oplog and therefore no transactions, and a single-node replica set, which has both. The same tests run against each and assert whichever outcome is correct there — a rollback that really unwinds, or an error naming the documents it could not remove. Two bugs came out of running it. A standalone could not be seeded at all: `StartSession` and `StartTransaction` are client-side bookkeeping and both succeed there, so the documented fallback to writing without a transaction was never taken and the first write failed with "Transaction numbers are only allowed on a replica set member or mongos". And every string field in every collection came back without a generator, because the driver reported the BSON spelling `string`, which the inference step does not recognise. Both are fixed; the BSON name is still what `Column.Native` carries.

Cassandra is tested against 5.0, and ScyllaDB rides on the same tests since it speaks the same protocol and carries the same catalog. Two bugs came out of it, both the same shape as the ClickHouse one and both fatal to a whole run: a generated float into a `decimal` column failed with "can not marshal float64 into decimal", and a generated UUID into a `uuid` column failed with "can not marshal uuid.UUID into uuid" — gocql marshals those from `inf.Dec` and `gocql.UUID` and from nothing else. Between them that is every money column and every key column in a schema that uses them.

Elasticsearch is tested against 8.15, and cost three fixes. Its mapping types are its own — `keyword` is the type of every identifier and email in a schema, `long` of every counter — and an unrecognised type is not merely unclassified but skipped, so every document the seeder wrote came out missing those fields. `--truncate` could silently empty nothing: delete-by-query only sees what is searchable, and a document written by `_bulk` is not searchable until a refresh, so a run that followed a recent one kept the old documents and added to them. And an address column — `ip` here, `inet` on Postgres — had no generator anywhere in Seedora, so it was skipped on one engine and rejected document by document on the other; there is one now.

Neo4j is tested against 5, and it is the one engine on the non-relational list whose transaction needs no apology — a rollback really unwinds, which the tests now check rather than assert. Its bug was the quietest one yet: a `Long` property was given a text generator, because Cypher's type names are not ANSI spellings and a property the database reports as mandatory gets unskipped and filled anyway. Neo4j is schemaless and stores whatever it is handed, so nothing failed — the graph was simply wrong. Relationship types are introspected and refused for seeding on purpose: a relationship needs two endpoint nodes and a row of generated values names neither.

DynamoDB is tested against the local emulator, which answers the same API — the service itself needs an account and bills per request, so that is as close as CI gets, and the row above says "emulator" rather than claiming more. Its bug was the loud kind for once: a `number` key attribute was given a text generator, and the service refused the write with `Type mismatch for key`.

Redis is tested too, and its tests are mostly about the refusal. `Introspect` returns an error rather than a schema: there is no catalog, and splitting keys on `:` to invent tables would hand back a fabrication the user could not tell from a real catalog — `user:1` and `user:1:sessions` share a prefix and are not the same thing. Given a schema (which a key template would eventually supply) the rest works, and the tests cover it: a row is a hash under `table:<key>`, a truncate stays inside the prefix, and `Rollback` refuses because MULTI/EXEC is isolation rather than atomicity. Running it also found the bug with the widest reach in this batch — see below — since a key-value store is where a repeated key is silent.

Firebird runs the same end-to-end suite the relational engines run, and passed it without a driver fix. It is worth knowing what it costs: there is no COPY, no bulk protocol, and INSERT takes one row of VALUES, so its bulk path is one prepared statement executed per row. Two things about it differ from the rest and neither is a display choice — an unquoted identifier is folded to upper case and reported that way, so a table written as `users` really is named `USERS`; and there is no `TRUNCATE` of any kind, so `--truncate` is a `DELETE`.

Oracle runs the same suite, against the 23 Free image, and cost one fix. `NUMBER` is not a spelling the inference step knows, and an unclassified column is matched on its name alone — so `id NUMBER` matched the name "id", which means a UUID nearly everywhere else, and the run died on `ORA-01722: unable to convert string value containing 'e' to a number`. The scale decides which kind of number it is now. Two Oracle facts worth knowing before pointing Seedora at one: DDL commits the open transaction, so a schema change made in the diagram cannot be rolled back; and `TRUNCATE` is DDL there too, so `--truncate` is a `DELETE`.

One difference worth knowing: on CockroachDB `--truncate` does not reset sequences, because CockroachDB has no `RESTART IDENTITY`. The same `--seed` reproduces the same row contents there but not the same primary keys.

**Written, not yet tested**

| Family | Engines |
| --- | --- |
| Relational | SAP HANA, Vertica |
| Analytical | Redshift, Databricks |
| Warehouse | Snowflake, BigQuery |

None of these can be CI-tested, and each is untestable for its own reason. Snowflake, BigQuery and Databricks need an account and bill per run. Redshift and Aurora are managed services with no container to stand in for them. Vertica's community image is gone: `vertica/vertica-ce` no longer resolves, `opentext/vertica-ce` requires a login, and the one image that does pull — `opentext/vertica-k8s` — ships no `admintools` and no entrypoint, because it is meant to be handed a command by the Kubernetes operator rather than to stand a database up on its own. SAP HANA Express pulls, at roughly 13 GB for an amd64-only image needing 8 GB of RAM, which is more disk than a hosted runner has.

So the whole remaining list is verified by hand or not at all. [docs/verifying-a-cloud-engine.md](docs/verifying-a-cloud-engine.md) is the checklist, and each engine keeps saying "written" until somebody works through it and reports what happened.

Two things about MySQL are worth knowing before you point Seedora at one. Schema changes made in the diagram cannot be rolled back: MySQL commits the open transaction before every DDL statement, so a batch that fails part way leaves the earlier statements applied, and the review dialog says so. And truncation is `DELETE` rather than `TRUNCATE`, because `TRUNCATE` is DDL there and would commit the transaction that a failed run is meant to unwind — so emptying a table that another table's rows still point at is refused, and the error names the constraint.

### The transaction promise, and where it breaks

A run is one transaction, and a failure leaves the database exactly as it was. Most engines honour that. Several cannot, and the drivers say so rather than pretending: ClickHouse, Trino, Databricks, Snowflake, BigQuery, Cassandra, Elasticsearch, DynamoDB and Redis all commit as they write. Their `Rollback` returns an error naming what is already permanent instead of returning nil as though it had undone something. Redshift can roll back and does.

Schema inference differs by family too. Relational and analytical engines are introspected from the catalog, so mapping is automatic. Cassandra and Elasticsearch have a real typed schema and behave almost the same way. Neo4j and DynamoDB expose part of one. MongoDB has no catalog at all, so its driver infers columns by sampling documents — inference from data, not a declared schema. Redis has nothing to read, and says so rather than inventing a catalog.

### Which engines your binary has

Linking every driver into one executable produces a 109 MB download, most of it three cloud SDKs that arrive with gRPC, protobuf, and a generated API surface for the whole platform. So the engine set is chosen at build time.

| Build | Size | Engines |
| --- | ---: | --- |
| default | 21.0 MB | PostgreSQL, MySQL, SQLite, SQL Server, ClickHouse |
| `-tags enterprise` | 37.7 MB | adds Oracle, SAP HANA, Vertica, Firebird, Trino |
| `-tags nosql` | 33.7 MB | adds MongoDB, Redis, Cassandra, Elasticsearch, Neo4j, DynamoDB |
| `-tags warehouse` | 66.8 MB | adds Snowflake, BigQuery, Redshift, Databricks |
| `-tags all` | 109.4 MB | everything |

Releases ship the default build for all five targets, and the tagged builds for linux/amd64 and darwin/arm64. Sizes are `CGO_ENABLED=0 go build -trimpath -ldflags "-s -w"` on darwin/arm64, measured rather than estimated.

Adding an engine means implementing `db.Driver` and `db.Tx` in a package under `internal/db` and importing it from the right `cmd/seedora/drivers_*.go`. Nothing above the driver layer branches on which database it is pointed at.

[`docs/engines.md`](docs/engines.md) has the per-driver byte costs and the reasoning behind the tag sets.

## Safety

Seedora is a development tool and defaults to assuming you did not mean to run it against production.

It refuses to connect when the database name contains `prod`, `production`, `live`, `master`, or `primary` at a word boundary, or when the host looks like a managed instance — RDS, Neon, Supabase, PlanetScale, Cockroach Cloud, Timescale. Any non-local host is refused. `--i-know-what-im-doing` bypasses the check, and it is spelled out in full so nobody types it without reading it.

Local targets are never guarded. That is deliberate: a guard that fires on `localhost` would train people to pass the bypass flag by reflex, which would defeat it everywhere it matters.

The guard is a speed bump, not a permission system. It is a heuristic over a connection string, and it cannot know what your database is for.

Truncation is opt-in, and the UI shows the row count that will be destroyed before it runs. Credentials stay in the DSN, the environment, or the per-machine connection store, and are never written to `seedora.yaml`.

### The UI is only answerable from its own page

The UI holds a live database connection and has no password, because the only client is meant to be the tab Seedora just opened. Binding to loopback does not achieve that on its own: any page open in the same browser can send requests to `http://127.0.0.1:7777`, and a domain an attacker points at `127.0.0.1` is treated by the browser as that domain's own origin. So two separate checks run on every request, reads included — `/api/state` carries your schema and `/api/connections` carries the databases this machine has connected to.

- **Is it from the Seedora page?** `Sec-Fetch-Site` must be `same-origin` or `none`, and an `Origin`, when the browser sends one, must match. A page on another site — including another port on `localhost`, which is another origin — is refused with `403`.
- **Is it addressed to Seedora?** While bound to loopback, the `Host` header must be `localhost`, `127.0.0.1`, or `[::1]`. This is what a rebound DNS name cannot fake, and it is the only header that catches it. `localhost` is matched as a name rather than resolved, because a resolver is exactly what such an attack controls.

Requests carrying neither `Sec-Fetch-Site` nor `Origin` are allowed: that is `curl`, a script, and the tests, and no web page can produce one. Binding somewhere other than loopback with `--host` relaxes the `Host` check only — publishing the port is a deliberate act, and the name it is then reached by is yours. The cross-site check still applies.

## Contributing

Issues and pull requests are welcome. To build locally:

```bash
git clone https://github.com/bakhod1r/seedora
cd seedora
make demo    # builds a throwaway SQLite database under tmp/
make dev     # runs the UI against it
make test    # unit tests
make race    # unit tests under the race detector
make build   # single binary with the UI embedded
```

The UI is embedded with `go:embed` and has no build step, no bundler, and no `node_modules` — editing `internal/ui/assets/` and rebuilding is the whole loop.

Generation runs on a worker pool, so `make race` is not optional for changes under `internal/seed`.

New database engines implement `db.Driver` and `db.Tx` in a package under `internal/db`, and are enabled by importing that package from `cmd/seedora`. Generators come from [synth](https://github.com/bakhod1r/synth); a new one belongs upstream, and is picked up here by adding it to the catalogue in `internal/ui/generators.go`.

## Built on

- [synth](https://github.com/bakhod1r/synth) — the generation engine: name-based inference, ~130 generators, 52 locales, referential and temporal coherence.
- [oneenv](https://github.com/bakhod1r/oneenv) — configuration and credentials: the `.env` cascade, secret files, and the `Secret[T]` wrapper that keeps the DSN out of logs.
- [pgx](https://github.com/jackc/pgx) — the PostgreSQL driver and its `COPY` implementation.
- [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) — SQLite in pure Go, so the binary needs no cgo.

## License

MIT — see [LICENSE](LICENSE).
