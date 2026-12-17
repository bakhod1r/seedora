# Verifying an engine by hand

Some engines cannot be tested the way the rest are, and every engine still
marked **written, not tested** is one of them.

Snowflake, BigQuery and Databricks each need an account and bill for what a test
run does. Redshift and Aurora are managed services with no container to stand in
for them. Vertica's community image is no longer public — `vertica/vertica-ce`
does not resolve, `opentext/vertica-ce` requires a login, and the image that does
pull, `opentext/vertica-k8s`, carries no `admintools` and no entrypoint because
the Kubernetes operator is expected to supply both. SAP HANA Express pulls but is
roughly 13 GB, amd64 only, and wants 8 GB of RAM, which is more disk than a
hosted runner has.

CI can never turn any of them green, so the README keeps saying **written, not
tested** — and will keep saying it until somebody works through this list and
reports the result.

Aurora and Redshift are here for a different reason. Aurora speaks the Postgres
and MySQL wire protocols, so Seedora needs no driver for it; Redshift speaks
Postgres' and reuses pgx. Neither can be containerised — both are managed
services — so the same checklist applies to them, minus everything about a
warehouse. Redshift is also the one engine in this document that can roll back,
so step 4 below is the opposite for it: the interrupted rows must be gone.

This is not a script, on purpose. A script that runs against somebody's paid
account is a thing that runs up a bill unattended.

## Before you start

- A database, schema, or dataset **created for this and empty**. Every step
  below writes rows, and one of them truncates. Nothing here should ever point
  at a database that holds anything.
- A build with the engine linked in: `go build -tags warehouse ./cmd/seedora`
  (Snowflake, BigQuery, Databricks, Redshift) or `-tags enterprise` (SAP HANA,
  Vertica) — the default binary does not carry them.
  There is no flag that lists what a binary has: a build without the engine
  refuses the DSN with `no driver for "snowflake"` and names the schemes it
  does carry, which is the check.
- A budget in mind. The row counts below are deliberately small; the point is
  whether the driver is right, not how fast it is.

## The checklist

Work down it in order. A step that fails is the answer — stop and write it
down, rather than working around it and continuing.

### 1. Connect and introspect

```sh
seedora run --dsn "$DSN" --dry-run
```

`run` is the headless command; with no subcommand Seedora opens the mapping UI
instead, which is not what a checklist wants.

- [ ] It connects, and the engine name it prints is the right one.
- [ ] Every table in the schema is listed, with its columns and types.
- [ ] A type the engine has and the others do not (`VARIANT`, `STRUCT`,
      `ARRAY`, a geography type) is reported rather than dropped or guessed at.
- [ ] Foreign keys are read where the engine records them, and where it does
      not — BigQuery's are advisory, Snowflake's are not enforced — the tool
      says the relationship is declared but unenforced instead of silently
      seeding as though it were.

### 2. Seed a small table

```sh
seedora run --dsn "$DSN" --rows 100
```

- [ ] 100 rows land, counted in the warehouse's own console, not in Seedora's
      summary.
- [ ] Every column holds a value of the right type. A number written as a
      string is the common failure here and it does not always error.
- [ ] Timestamps carry the right zone. A warehouse that stores UTC and displays
      local is the case worth looking at twice.
- [ ] A unique column is unique, and a foreign key column holds values that
      exist in the parent.

### 3. Seed something large enough to batch

```sh
seedora run --dsn "$DSN" --rows 50000
```

- [ ] It completes, and the row count is exact — not the batch size rounded.
- [ ] The bulk path the driver claims is the one that ran. Each of these engines
      has a staged or streaming load, and falling back to row-by-row INSERT is
      both slow and expensive; the warehouse's query history says which
      happened.
- [ ] What it cost is worth writing down next to the result.

### 4. The transaction promise

These engines commit as they write, which Seedora's drivers are supposed to
admit rather than paper over.

- [ ] Interrupt a run part way (Ctrl-C, or a deliberately bad plan).
- [ ] The rows written before the interruption are **still there** — that is
      the expected result for these engines.
- [ ] Seedora says so: the error names what is already permanent rather than
      reporting a rollback that did not happen.

### 5. Determinism

```sh
seedora run --dsn "$DSN" --rows 1000 --truncate --seed 42
```

- [ ] Run it twice. The rows are identical both times.
- [ ] Run it with `--seed 43`. The rows differ.
- [ ] `--truncate` emptied the table rather than appending to it.

### 6. The schema editor, if the engine supports DDL

- [ ] Create a table from the diagram and apply it. The SQL shown is the SQL
      that ran.
- [ ] The review dialog's promise matches the engine: on one that cannot roll
      DDL back, it must say so, the way the MySQL path already does.

## Reporting it

Open an issue titled `verify: <engine>` with the engine's version, the build
tag used, the date, and every box above as it actually came out — including the
ones that failed. A checklist with an unexplained gap in it is not evidence,
and "tested" is a claim this project only makes about things somebody watched
work.

When every box is ticked, the engine's row moves out of "written, not tested"
in `README.md`, with a note saying it was verified by hand rather than by CI,
since that is a weaker claim than a container that reruns on every push.
