# Changelog

Notable changes, newest first. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow
[semantic versioning](https://semver.org/spec/v2.0.0.html).

Until `1.0.0`, a minor version may change `seedora.yaml` in a way that needs an
edit. Anything that does is called out under **Changed** with what to do about
it.

## [Unreleased]

### Added

- **Three more ways to install it.** `install.sh` works out the platform,
  downloads the matching archive, and verifies it against the release's
  `checksums.txt` — refusing to install anything it cannot check, and never
  reaching for `sudo` inside a pipe from the internet. A Homebrew formula is
  rendered from those same checksums at release time, attached to the release,
  and pushed to a tap when one is configured. And there is a `Dockerfile`: the
  image carries the standard engine set, takes `--build-arg TAGS=` for the
  others, runs as a non-root user, and is published to GHCR for amd64 and arm64.

- **Index advice.** A run of 100,000 rows or more into a table with secondary
  indexes now names them, and prints the `DROP` and the `CREATE` that puts each
  back. The `CREATE` is the engine's own spelling where the catalog can produce
  one — Postgres and SQLite — and is left out rather than reconstructed where it
  cannot, since a rebuild statement that quietly loses a prefix length or a
  partial predicate is worse than none. The seed dialog says the same thing.

  It suggests and never acts, and there is no flag that would. A unique index is
  never named, because the run relies on it to catch a collision; nor is a
  primary key. Dropping an index this tool did not create is a decision about
  somebody's database, not about a load.

- **The schema editor's dialogs are covered in a real browser.** `tests/browser/`
  drove the diagram and the seeding run but never opened the dialog that writes
  DDL, which made the largest surface the least tested one. `schema_test.py`
  sketches a table and applies it, reads the SQL and presses Cancel, adds and
  drops a column on an existing table, takes a drop back, checks that a refused
  batch reports every problem and renders no SQL, and imports a `.sql` file —
  asserting that the tables the database already has are dropped from the batch.
- **The context menus are covered too.** `menu_test.py` drives the canvas, card,
  and line menus, runs an item from each, and checks the two things that have to
  hold together: the application's menu opens and the browser's own is
  suppressed. A draft card is the exception and is asserted as one — it has no
  menu, and the browser keeps its.
- **A schema change is refused while a run is in flight**, and now something
  says so. The guard lives in the handler, not in the page that hides the
  control, and no test had ever reached it.

- **SQL Server is tested, not just written.** `make mssql-up` starts one, the
  integration suite runs against it through `SEEDORA_TEST_SQLSERVER`, and a new
  `engines` workflow runs the whole suite against a 2022 container. It is the
  first engine outside the Postgres and MySQL families to be exercised against a
  live server, and it needed no change to `db.Driver` — which is the useful part
  of the result. Its README row moved with the job that proves it.
- **ClickHouse is tested too**, by the driver's own live tests rather than by
  the shared suite — that one is written around foreign keys and a transaction
  that unwinds, and this engine has neither. `make clickhouse-up` starts one and
  the `engines` workflow runs them. They cover introspection of the types no
  other engine has, a full `seed.Run`, and the `Rollback` that must refuse: it
  returns an error naming the rows already written, and until now nothing had
  ever checked that against a live server.
- **Trino is tested**, against a `memory` catalog — the stock image carries no
  connector that accepts a write, and what a statement may do there is the
  connector's answer rather than Trino's. `make trino-up` sets one up. The
  driver needed no fix: its `Rollback` already refused and named the rows
  already written, and a `DELETE` the connector declines already pointed at the
  connector. Both are now checked against a live coordinator rather than
  asserted in a comment.
- **MongoDB is tested**, on both deployments it behaves differently on: a
  standalone with no transactions and a single-node replica set with them.
  `make mongo-up` and `make mongo-rs-up` start them, and the CI job runs the
  matrix. The tests read which deployment is on the other end and assert the
  behaviour correct for it. This is the only driver that infers a schema by
  sampling documents, and that inference had never run.
- **Cassandra is tested**, against 5.0, and ScyllaDB rides on the same tests:
  same protocol, same catalog. `make cassandra-up` starts one. Of the
  non-relational engines this is the one that fits the model almost unchanged —
  `system_schema` is a real catalog and nothing is inferred — so the tests are
  about the two things that do not fit: a compound primary key whose spelling
  order is not the column order, and a `Rollback` that cannot undo anything
  because CQL has no transaction.
- **Elasticsearch is tested**, against 8.15. `make elastic-up` starts one. An
  index's mapping is a real declared schema, so the tests are about what that
  schema does not have — no keys, no NOT NULL, nothing inferred — and about the
  two things `_bulk` gets wrong quietly: a per-document rejection behind a 200,
  and documents that are not searchable until a refresh.
- **An address column now has a generator.** `inet` on Postgres and `ip` on
  Elasticsearch classified as nothing, and an unrecognised type is skipped — so
  the column was left out of every row on one engine and rejected document by
  document on the other. Both now infer an IPv4 generator.
- **Neo4j is tested**, against 5. `make neo4j-up` starts one. It is the only
  engine on the non-relational list with a real transaction, so the tests check
  that a rollback unwinds rather than taking the comment's word for it, and that
  a relationship type is refused for seeding — a relationship needs two endpoint
  nodes and a row of generated values names neither.
- **DynamoDB and Redis are tested**, which is the last two of the non-relational
  list. `make dynamo-up` starts the emulator — the same API the service answers —
  and `make redis-up` a Redis. The Redis tests are mostly about `Introspect`
  refusing: there is no catalog, and inventing tables from key prefixes would be
  a fabrication the user could not tell from a real one.
- **Firebird is tested**, against 5.0, and by the shared suite rather than a
  driver-specific one: it is relational and keeps the transactional promise, so
  it answers the same questions the other relational engines do. `make
  firebird-up` starts one. It passed without a driver fix. The suite's helpers
  now find a table and a column whatever case the engine keeps its names in,
  because Firebird folds an unquoted identifier to upper case and that is the
  name, not a display choice.
- **Oracle is tested**, against the 23 Free image and by the shared suite.
  `make oracle-up` starts one.
- **A checklist for the engines CI cannot reach.**
  `docs/verifying-a-cloud-engine.md` says what to run against each of them, what
  counts as a pass, and how to report it. That is now the whole remaining list,
  and each is untestable for its own reason: Snowflake, BigQuery and Databricks
  bill per run; Redshift and Aurora are managed services with no container;
  Vertica's community image is no longer public, and the one that still pulls is
  an operator payload with no entrypoint and no `admintools`; SAP HANA Express is
  a 13 GB amd64 image wanting 8 GB of RAM, which is more disk than a hosted
  runner has. "Tested" is a claim about these that only a person can make.

### Changed

- The browser tests' fixtures moved to `tests/browser/conftest.py` and the
  schema tests got a server and a database of their own. They apply DDL, and
  sharing a database would make each suite's result depend on whether the other
  ran first.

### Fixed

- **A sole primary key column is now treated as unique.** A relational catalog
  usually carries a unique index for it and this changes nothing there. Where
  there is none — DynamoDB's key schema, a Redis key template, a document store
  — it was the only statement of uniqueness available and nothing used it, so
  the generator repeated keys. On an engine that enforces them that is a failed
  insert; on a key-value store it is a silent overwrite, which is how a run
  reported 500 rows and left 388 behind. A compound key is unchanged: the pair
  is what is unique, and the seeder already assigns those as pairs.
- **An Oracle `NUMBER` column was filled with a UUID.** `number` is not a
  spelling inference knows, and an unclassified column is matched on its name
  alone — so `id NUMBER` matched "id", which means a UUID nearly everywhere
  else, and the run died with `ORA-01722`. Oracle's type names are normalised
  now, with the scale deciding whether a `NUMBER` is a whole number or not.
- **A DynamoDB `number` key attribute was filled with words**, and the service
  refused the write with `Type mismatch for key`. The attribute vocabulary —
  `string`, `number`, `binary` — is not the ANSI spellings inference classifies
  on, and a key may not be skipped, so it got the unclassified text fallback.
- **A Neo4j `Long` property was filled with words.** Cypher's type names —
  `String`, `Long`, `DateTime` — are not the ANSI spellings inference
  classifies on, and a property the database reports as mandatory is unskipped
  and given a generator anyway, which for an unclassified type is a text one.
  Neo4j is schemaless and stores what it is handed, so nothing failed and the
  graph was quietly wrong. The types are normalised now; list types are still
  left alone, since no scalar generator produces a list and an absent property
  beats a wrong one.
- **Every non-ANSI Elasticsearch field was left out of every document.** The
  driver reported the mapping's own type names — `keyword`, `long`, `ip`,
  `scaled_float` — and inference classifies on the conventional SQL names. An
  unrecognised type is not merely unclassified: it is skipped, so those fields
  were absent from everything the seeder wrote. The type is normalised now, and
  `Column.Native` still carries the mapping's name.
- **`--truncate` could empty nothing on Elasticsearch, and say it worked.**
  Delete-by-query only sees documents that are searchable, and one written by
  `_bulk` is not searchable until a refresh — up to a second later. A run
  following a recent one therefore kept the old documents and added to them. The
  index is refreshed before the delete now.
- **A decimal or a UUID column could not be seeded on Cassandra.** gocql
  marshals a CQL `decimal` from `inf.Dec` and a `uuid` from `gocql.UUID`, and
  from nothing else; the generator produces a float64 and a google/uuid value,
  so each failed the entire write with `can not marshal float64 into decimal`
  and `can not marshal uuid.UUID into uuid`. Between them that is every money
  column and every key column in a schema that uses them. Both are converted per
  column now, and the decimal is built from the value as it reads rather than
  from the binary float nearest to it.
- **A standalone MongoDB could not be seeded at all.** The driver documents a
  fallback for deployments with no transactions — most local development runs
  one — but the fallback was never taken: `StartSession` and `StartTransaction`
  are client-side bookkeeping and succeed on a standalone, and the refusal only
  arrives on the first write, as `Transaction numbers are only allowed on a
  replica set member or mongos`. The deployment is now asked once, at connect
  time, with `hello`.
- **Every MongoDB string field came back without a generator.** The driver
  reported the BSON spelling — `string`, `int`, `bool` — and inference
  classifies on the conventional SQL names, so the commonest field in any
  document database was unclassified and left to be mapped by hand. The type is
  normalised now; `Column.Native` still carries the BSON name, which is the
  vocabulary a `$jsonSchema` validator uses.
- **A decimal column could not be seeded on ClickHouse.** The generator produces
  a float for a `DECIMAL`, and ClickHouse's native protocol has no conversion
  for one: `converting float64 to Decimal(10, 2) is unsupported` failed the
  whole batch, which is every money column in every schema that has one. The
  driver now converts per column, `Nullable(Decimal)` and a NULL included. Found
  by running the driver against a real server for the first time.
- **CI ran `node --test tests/ui/`**, the invocation 0.7.0 fixed in the
  Makefile. It works only because the workflow pins Node 20; from 24 on the
  directory resolves as a module and the step fails before running a test. It
  globs the files, the way `make test-js` does.

## [0.7.0] — 2026-08-22

### Changed

- **The diagram packs tighter.** Cards sat 36px apart horizontally and 12px
  vertically, which read as a scatter rather than a schema. They are now 28px
  and 8px. 28 is a floor, not a preference: the edge router only treats a
  corridor wider than 26px as a lane, so a narrower gap would push the arrows
  along the sides of the cards instead of down the channel between the columns.
- **The view controls moved to the canvas rail.** Theme, "Fold all", and "Tidy
  up" were in the top bar, away from the fit control they are used with. They
  are icon buttons under it now, and each has a keyboard shortcut.

### Fixed

- **`make test-js` did not run.** `node --test tests/ui/` resolves the directory
  as a module under Node 24 and fails before running anything, which the
  `test-all` target inherited. It globs the test files instead.

## [0.6.1] — 2026-08-20

Three ways a run could be wrong without saying so. All three were found by
running 0.6.0 against a real schema rather than by reading the code.

### Fixed

- **`--dry-run` never reached the database, so it proved nothing.** It generated
  every row and threw them away. Everything the flag is meant to catch — a CHECK
  constraint, a unique index, a foreign key, the encoding of a value into its
  column's type — is enforced on the server, so a dry run passed seventeen
  tables and the same config then failed on the first one. It now writes every
  row inside the transaction and rolls the transaction back, which tests exactly
  what a real run would face and keeps nothing. On an engine whose transaction
  cannot be undone, writing would seed the database rather than pretend to, so
  there it still generates and stops — and says so instead of reporting the same
  success.
- **`rows: 0` was silently overwritten with the inferred default.** A merge could
  not tell "seed nothing from this table" from "no count was given", so the way
  the README documents for leaving a table out did the opposite: 32 tables set
  to zero were re-scanned and each seeded a thousand rows.
- **A sequence into a text column failed at the wire.** The counter was always
  written as an integer, so `provider_uid VARCHAR` produced `unable to encode 1
  into binary format for varchar` rather than "1". The column's type decides how
  the counter is written.

## [0.6.0] — 2026-08-20

Everything here comes from one schema that Seedora could not seed: 33 million
users, where the invariants live in `CHECK` constraints and partial unique
indexes rather than in the column list. A seeder that reads only columns,
single-column uniqueness and foreign keys produces data that schema rejects —
and rejects at the write, minutes into a load, naming a constraint rather than a
reason.

### Added

- **`CHECK` constraints are read, and the ones that can be satisfied are.** A
  single-column regex — `CHECK (nickname ~ '^[a-zA-Z0-9_]{3,30}$')` — becomes a
  new `pattern` generator that generates from the expression itself, so a
  constraint Seedora has never seen works the same as one it has. That covers
  the case no name-based generator can reach: nothing called `sentence` will
  ever produce an argon2id hash, and `^\$argon2id\$v=\d+\$m=\d+,t=\d+,p=\d+\$`
  says exactly what one looks like. Constraints over more than one column are a
  statement about a combination that per-column generation cannot promise; those
  are named by `seedora scan` and `seedora validate` before a run rather than
  arriving as a rejected batch during one.
- **`--tx-per-table`, for runs one transaction cannot hold.** A hundred million
  rows in a single transaction grows the WAL without bound, holds off autovacuum
  for the duration, and turns a failure in the last table into a rollback of
  everything before it. The single transaction stays the default, because
  all-or-nothing is the right trade nearly always; this is the escape hatch for
  when it is not, and a run that stops can be continued with `--append`.
- **`start:` on a sequence.** A table whose ids live in an external space — a
  shard's range, another system's id base — was not seedable at all, because the
  counter always began at 1.
- **`--append-unique-cap`.** The memory `--append` may spend per unique text
  column, for a machine with the headroom to spend more.

### Fixed

- **Partial and expression unique indexes were ignored, so runs generated
  duplicates.** Introspection filtered on `indpred IS NULL`, which drops exactly
  the indexes a schema with soft deletes is built from: `UNIQUE (nickname) WHERE
  deleted_at IS NULL` was not read as unique, and 33 million nicknames collided.
  A partial unique index is now treated as unique — generating every value
  distinct satisfies a constraint that covers fewer rows, so this is over-strict
  and never wrong. An index over `lower(col)` is read as what it is: uniqueness
  over the folded value, where `Bob` and `bob` are one key and were previously
  both let through.
- **A soft-delete column was filled like any other nullable column.** Inference
  gave `deleted_at` a 5% sprinkle of values, and every row that got one fell out
  of every index whose predicate is `WHERE deleted_at IS NULL`. The load
  succeeded, the constraints held, and the dataset silently stopped measuring
  what it was built to measure. A column that every partial index on the table
  requires to be NULL is now written NULL.
- **A unique foreign key was drawn at random, which is not a one-to-one.** Each
  child took a random parent from the pool, so one parent collected several
  children and most collected none — and then the unique constraint rejected the
  duplicate. Parents are now handed out in order, and a plan asking for more
  children than there are parents is refused at planning time rather than
  hundreds of thousands of rows into the write.
- **`--append` refused any table with more than ten million rows.** It held
  every existing value of every unique column in memory to generate around them.
  It no longer reads integer columns at all — uniqueness against one needs a
  single number, since everything above the maximum is free — and does not read
  UUID columns either. Only text columns pay the cap, and it is now settable.
- **A `NOT NULL` column with no database default could be left out of the
  insert.** A low-confidence inference reached for a default that did not exist,
  the column was written as NULL, and the row was rejected.

## [0.5.0] — 2026-08-13

### Added

- **Three more engines tested, and seventeen more written.** CockroachDB,
  YugabyteDB and TiDB now run the end-to-end suite in CI alongside PostgreSQL,
  MySQL and SQLite: introspect a real catalog, seed it, read the rows back,
  check that unique columns are unique and foreign keys point at rows that
  exist. They needed no driver code of their own — they speak a wire protocol
  Seedora already drives — but they did need two fixes to the Postgres driver,
  which is the argument for testing rather than assuming. Seventeen further
  drivers are written and compile but have not been run against a live server:
  SQL Server, Oracle, SAP HANA, Vertica and Firebird; ClickHouse, Trino,
  Redshift and Databricks; Snowflake and BigQuery; and MongoDB, Elasticsearch,
  Cassandra, DynamoDB, Neo4j and Redis. The README separates the two claims and
  does not blur them into "supported".
- **Build tags, because one binary cannot hold every driver.** Linking all of
  them produces a 109.4 MB download, most of it three cloud SDKs arriving with
  gRPC, protobuf and a generated API surface for a whole platform. The engine
  set is now chosen at build time: default 21.0 MB (PostgreSQL, MySQL, SQLite,
  SQL Server, ClickHouse), `-tags enterprise` 37.7 MB, `-tags nosql` 33.7 MB,
  `-tags warehouse` 66.8 MB, `-tags all` 109.4 MB. Releases ship the default
  build for all five targets and the tagged builds for linux/amd64 and
  darwin/arm64. Sizes are measured, not estimated.
- **An honest transaction contract for engines that cannot honour it.**
  ClickHouse, Trino, Databricks, Snowflake, BigQuery, Cassandra, Elasticsearch,
  DynamoDB and Redis commit as they write. Their `Rollback` returns an error
  naming exactly what is already permanent rather than returning nil as though
  it had undone something, and each driver documents at the point of use what a
  mid-run failure leaves behind. Snowflake and BigQuery open no transaction at
  all, since one covering half a run is worse than none. Redshift can roll back
  and does.

### Fixed

- **Introspection returned no tables on CockroachDB.** The column query
  filtered on `NOT c.relispartition`, and CockroachDB reports that column as
  NULL — `NOT NULL` is NULL, so every table was dropped from the result and
  seeding failed on an empty schema.
- **Truncation failed on YugabyteDB whenever a plan covered a parent and its
  child.** Yugabyte cannot truncate the same relation twice inside one
  transaction, and Seedora truncated the child in its own right and then again
  through its parent's `CASCADE`. Truncates are now a single batched statement,
  which is also one round trip instead of several on every engine.

### Removed

- **DuckDB is dropped rather than deferred.** Its Go driver bundles a C++
  library across 25 cgo files, so linking it means `CGO_ENABLED=1` and a
  cross-compiler for each release target. The single binary is worth more, and
  saying no is better than leaving it on a roadmap as though it were coming.

## [0.4.0] — 2026-08-12

### Added

- **`seedora dump`, writing generated rows to files.** The same run — same
  plan, same insertion order, same foreign keys and uniqueness — with only the
  destination changed: one file per table, in `csv`, `json`, or `sql`.
  `internal/export` is a `db.Driver` and a `db.Tx` rather than a second code
  path, so a fixture is the data the seeder would have written. The schema
  still comes from a real database; nothing is written to it and the
  transaction is rolled back. Children point at rows in the fixture rather
  than at rows in a database the fixture will never be loaded into, a primary
  key the database would have assigned is assigned here instead (single-column
  integer keys only), and a `DECIMAL(10,2)` is written with two decimal places
  rather than a binary float's worth. Nothing reaches disk before commit, so a
  failed run leaves no partial fixture.
- **`--append`, for topping up a table that already has rows.** A run assumes
  its tables are empty and a second one fails on the first unique column it
  collides with. With `--append` nothing is emptied — including tables the
  plan asks to truncate, since that setting describes a run starting from
  empty — and every unique column is read back before the first row is
  generated, so the new rows are unique against the old. An integer collision
  counts on from the largest existing value. Refused with `--truncate`, whose
  meaning is the opposite, and on a join table, whose uniqueness is over the
  pair of foreign keys and cannot be read back one column at a time. Covered
  against SQLite, PostgreSQL and MySQL.
- **Undo and redo for plan edits**, on the toolbar and on `Cmd-Z` /
  `Cmd-Shift-Z`, over a bounded history of plan snapshots. Every plan edit
  already commits through `pushPlan`, so that is where a snapshot is taken and
  no individual edit has to remember. Both directions go through the server
  rather than reverting locally, a commit the server refuses records nothing,
  and the keystroke is ignored while a text field has focus. Connecting to
  another database clears the history. Scope is plan edits: schema changes,
  layout, and a committed run are each excluded — an applied `DROP TABLE` is
  not this tool's to reverse.
- **Clicking a key column lights the table it references**, scrolling it into
  view if it was off the board. A column with no reference lights its own
  card; a second click puts the canvas back.
- Motion for the edit controls, matching the rest of the page and listed in
  the reduced-motion switch that was already there.
- `make pg-up`, `make pg-down`, and `make test-all`, the Postgres counterparts
  to the MySQL pair plus one target that runs everything against both.

### Security

- **The UI answers only requests from Seedora's own page.** It holds a live
  database connection and has no password, and binding to loopback does not
  make it private: any page in the same browser can `POST` to
  `127.0.0.1:7777`, and a domain resolved to `127.0.0.1` is treated by the
  browser as that domain's own origin, which an `Origin` check alone cannot
  distinguish. Two checks now run on every route — `Sec-Fetch-Site` and
  `Origin` for where the request came from, `Host` for whether it was
  addressed to Seedora rather than to a rebound name. Reads are covered as
  well as writes: `/api/state` carries the schema and `/api/connections`
  carries every DSN this machine has connected to. Requests with neither
  header are allowed — `curl`, CI, the tests — since no web page can produce
  one. Binding past loopback with `--host` relaxes the `Host` check alone.

### Fixed

- **Two ways a 23-table schema failed to seed**, neither of which appears in a
  two-table one. A self-reference poisoned the foreign-key pool: an empty pool
  read before its own table had rows was cached, and every later child of that
  table got a cache hit on it. An empty pool is no longer cached. And a
  primary key that is also a foreign key was not seen as a one-to-one, because
  `Column.Unique` is read from the unique indexes and a single-column primary
  key does not always have one — on SQLite an `INTEGER PRIMARY KEY` is the
  rowid and `pragma_index_list` reports nothing. Being the sole primary key
  now counts as unique.
- **Folded cards no longer overlap.** A card's position was computed once and
  then kept, so it was still the position worked out for the height the card
  had at the time. Folding or unfolding changes that height, and the diagram
  ended up with cards written over each other. Positions are now recomputed
  from the current heights whenever the diagram is laid out, and only a card
  someone has dragged by hand stays where they put it.
- **A card stays the same size when it is being edited.** Pressing Edit grew a
  card by two thirds before anything had been edited. The reference field is
  now a popover in the top layer rather than a full-width control inside the
  card, column rows in edit mode get a track for their drop button, and
  dropping a table moved to the card's menu. Toggling Edit now changes a
  card's height by at most a pixel of rounding.
- **Seven undo defects** found by a whole-branch review, two of which lost
  work in ordinary use: `applyState` is now the single place that maintains
  `history.base`, so an undo after an import no longer discards the import;
  and `serialize()` chains `pushPlan`, `undo` and `redo`, closing the race an
  autorepeating `Cmd-Z` opened against a last-write-wins server.
- **The Postgres integration tests never ran.** They opened the database with
  `sql.Open("pgx", …)` but nothing imported `pgx/v5/stdlib`, so no driver by
  that name was registered — and the error was handled with `t.Skipf`, so CI
  set `SEEDORA_TEST_POSTGRES`, every subtest skipped, and the run reported
  success without executing. The driver is imported, and a target named by an
  environment variable that cannot be reached is now `t.Fatalf`.
- A `.pyc` from the browser tests was tracked. Untracked, and `.gitignore` now
  covers Python bytecode and the virtualenv.

### Changed

- The README's `~2,000,000 rows/s` generation claim is replaced with the
  measured figures, the machine they came from, and the command to rerun them.
  It also now documents `--append`, `seedora dump`, `--host`, and the other
  flags the table had been missing.

### Testing

- **The page in a real browser.** Twenty-four Playwright tests over Chromium
  against the 23-table demo schema: no console errors, every table drawn, no
  two cards overlapping at their rendered heights, no edge passing under a
  card, drags surviving a reload, folding, the inspector, zoom-to-fit, a
  seeding run watched over SSE, and no sideways scroll at 1280px. The
  dependency list is deliberately outside the build — nothing here is needed
  to compile, run, or ship Seedora. These found the two seeding bugs above.
- **The diagram's router and layout**, thirty-two headless tests under node's
  own test runner, with no `package.json` and no bundler: `app.js` is loaded
  in a `vm` against a stubbed DOM. All 600 ordered pairs of a 5x5 grid get a
  route crossing no other card.

## [0.3.0] — 2026-08-06

### Added

- **MySQL and MariaDB.** A third engine, end to end: introspection (including
  inline `ENUM` columns, `AUTO_INCREMENT` keys, and `TINYINT(1)` read as
  boolean), the mapping UI, the schema editor, migration history, and seeding
  through chunked multi-row `INSERT`. `mysql://` and `mariadb://` DSNs are
  accepted, as is the native `user:pass@tcp(host:3306)/db` form the MySQL
  client library uses.
- **`--migrations <path>`.** Seedora reads a project's migration directory,
  replays the `CREATE TABLE`, `ALTER TABLE ADD/DROP COLUMN`, and `DROP TABLE`
  statements in filename order, and creates the tables the database is missing
  before seeding them. Down migrations are skipped — a `.down.sql` file, a
  `down/` directory, or the half of a file after `-- +goose Down` or
  `-- migrate:down`. In the UI the missing tables are drawn as drafts and go
  through the usual SQL review dialog; nothing is applied unattended. This is
  not a migration runner: it records nothing, runs nothing in reverse, and
  alters no table that already exists.
- `POST /api/schema/scan` returns what a migrations directory holds and which
  of it the database does not have.
- An example, `examples/mysql-migrations/`: an empty MySQL and a directory of
  `.sql` files, seeded in one command.
- `make mysql-up`, `make mysql-down`, and `make dev-mysql`, and MySQL in CI.
- **Relationships drawn onto a table.** Dragging a key onto another table's
  card — rather than onto one of its columns — proposes the foreign key column
  that table is missing: `users.id` dropped on `orders` becomes
  `orders.user_id REFERENCES users(id)`, named, typed from the parent key, and
  reviewed as SQL before it runs.
- **Cardinality is asked, not assumed.** Dropping a key on a table asks which
  relationship it is before anything is proposed: one-to-many (a foreign key
  column), one-to-one (the same column, unique), or many-to-many (a join table
  named after both sides, with one key from each as its composite primary key).
  Each choice says what it will do to the schema.
- **Join tables seed correctly.** A composite primary key made of foreign keys
  constrains the pair, not either column, and drawing both at random collides
  almost immediately. The pairs are now assigned from the parent pools —
  distinct by construction, spread over the parents, reproducible from the
  seed — and a plan asking for more rows than there are combinations is
  refused before anything is written, with the arithmetic in the message.
- **The cardinality marker is a control.** Clicking the `1:N` label, or either
  crow's foot, asks what that relationship should be and makes it that. It is a
  mapping change first — one-to-one means the seeder gives each parent exactly
  one child — and then offers the unique index that makes the database enforce
  it (`add_unique`, a `CREATE UNIQUE INDEX`, which all three engines accept on a
  table that already exists). The line's context menu carries the same item, for
  the notation that draws no markers.
- **`add_foreign_key`.** After a relationship is drawn between two columns that
  both already exist, Seedora offers to add the database's own constraint, as
  one `ALTER TABLE … ADD FOREIGN KEY`. SQLite refuses it with the reason: there
  is no ALTER for it, and rebuilding the table is not something a seeding tool
  should do behind a drag.

### Changed

- Dragging a primary key onto a plain column now points the plain column at the
  key, not the other way round. A foreign key runs child → parent whichever way
  the mouse went, and the old behaviour made `users.id` a foreign key.

### Fixed

- A unique foreign key — a one-to-one — was filled by the ordinary uniqueness
  repair, which replaces a duplicate with the row's index. On a foreign key that
  is a value pointing at nothing. Those columns are now assigned distinct parent
  keys, and a run wanting more children than there are parents is refused with
  the arithmetic.
- Postgres introspection missed a column held unique by a `CREATE UNIQUE INDEX`
  rather than by a `UNIQUE` constraint: pg_constraint knows nothing about the
  index, and both enforce uniqueness identically. The seeder would generate
  duplicates and fail at the insert. It reads pg_index too now — which matters
  more since that is the spelling Seedora itself writes for a one-to-one.
- The browser's "Failed to fetch" is now the sentence it actually means: the
  server this page came from has stopped, start it again and reload.
- `tests` no longer depends on the order its tests run in: the MySQL smoke test
  built on tables another test created, and dropped none of its own, so CI ran
  it first and failed. It creates its own schema and cleans up after itself.
- staticcheck findings: an unused function in `internal/ui`, and a literal
  `%s` in a config test that hid what the test was checking.
- A name match that could not fit the column's type is no longer applied. `id
  BIGINT PRIMARY KEY` with no auto-increment matched the name "id", which means
  a UUID nearly everywhere else — on a strict engine that failed mid-run, and on
  a lax one it wrote zeros.
- `schema.sql` export now carries the auto-assignment of a key the database
  fills itself, as `AUTO_INCREMENT` on MySQL and `GENERATED BY DEFAULT AS
  IDENTITY` on Postgres. The catalog reports the type without it, so the
  exported script used to recreate the table with a key nobody assigns.
- `ddl.Parse` keeps `AUTO_INCREMENT` and `IDENTITY` as a fact about the column
  rather than dropping the clause, so an imported `.sql` file round-trips.

## [0.2.0] — 2026-08-06

### Added

- **Schema editor.** Tables can be sketched in the diagram and created for
  real: create a table, add a column, drop a column, drop a table. Every batch
  is rendered to SQL and shown before it runs, then applied in one transaction.
- **Draw relationships.** Dragging one column onto another table's column
  points the first at the second — a mapping change, not a migration.
- **Column order.** Columns can be dragged into any order within their table.
  The order is kept in `seedora.yaml` and used for display; a bulk load still
  writes in the order the catalog reports.
- **Import and export in three formats.** The mapping as `seedora.yaml`, the
  schema as `schema.sql`, and the diagram as a Mermaid script. A `.sql` file
  can be imported: its tables arrive as drafts with the SQL to review.
- **Diagram.** Zoom, fold a table down to its header, light up a table's
  relationships, follow one relationship as an animated flow, cardinality
  notation (crow's foot or labels), edges routed around cards rather than
  under them, and a line can be dragged out of the way.
- **Settings.** Relationship notation and flow animation, kept per browser.
- **Schema history.** `GET /api/history` answers "how did this schema get like
  this". No engine records DDL anywhere a query can reach, so it reads whatever
  a migration tool left behind — golang-migrate, Flyway, goose, Alembic, Atlas,
  Django, Knex, Rails — and merges it with the changes Seedora applied itself,
  which are logged per database with the SQL that ran.
- **A demo on GitHub Pages.** The real UI over a recording of the real API,
  generated from the example schema on every push so it cannot drift.
- **`SEEDORA_CONFIG_DIR`** overrides where the per-machine files live, for
  containers and for tests that must not write into a developer's own store.
- **Examples, benchmarks, and integration tests**, plus CI for tests, linting,
  releases, and the demo.

### Fixed

- **Preview's Regenerate produced identical rows.** The preview seed is fixed
  on purpose so a change in the output is a change the user made; Regenerate
  now mixes a nonce into it.
- **Foreign keys previewed as NULL against an empty parent**, which is every
  database nobody has seeded yet. The keys the parent is about to be given are
  generated instead.
- **A composite primary key rendered both an inline `PRIMARY KEY` per column
  and a table-level clause**, which is a syntax error on both engines.
- **`ALTER TABLE … ADD COLUMN` with a foreign key returned two Postgres
  statements joined by a semicolon in one string**, which the extended query
  protocol will not run. Each statement is now separate.
- **An unqualified `name` column was filled with a person's name on every
  table.** It now follows the table: people on `users`, a word on
  `categories`.
- **Page assets could be served from cache in mismatched versions**, producing
  a script that failed on an element the cached page did not have.

## [0.1.0]

First public version.

### Added

- PostgreSQL and SQLite: introspection, bulk insert, truncate.
- Generator inference per column from the catalog and the column's name.
- The mapping UI: a schema diagram where every column carries the generator
  that will fill it.
- `seedora.yaml`, with import and export.
- Seeding with live progress, dependency-ordered inserts, unique constraint
  handling, and a fixed `--seed` for reproducible runs.
- The production-target guard.

[Unreleased]: https://github.com/bakhod1r/seedora/compare/v0.9.0...HEAD
[0.9.0]: https://github.com/bakhod1r/seedora/compare/v0.8.1...v0.9.0
[0.8.1]: https://github.com/bakhod1r/seedora/compare/v0.8.0...v0.8.1
[0.8.0]: https://github.com/bakhod1r/seedora/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/bakhod1r/seedora/compare/v0.6.1...v0.7.0
[0.6.1]: https://github.com/bakhod1r/seedora/releases/tag/v0.6.1
[0.6.0]: https://github.com/bakhod1r/seedora/releases/tag/v0.6.0
[0.5.0]: https://github.com/bakhod1r/seedora/releases/tag/v0.5.0
[0.4.0]: https://github.com/bakhod1r/seedora/releases/tag/v0.4.0
[0.3.0]: https://github.com/bakhod1r/seedora/releases/tag/v0.3.0
[0.2.0]: https://github.com/bakhod1r/seedora/releases/tag/v0.2.0
[0.1.0]: https://github.com/bakhod1r/seedora/releases/tag/v0.1.0
