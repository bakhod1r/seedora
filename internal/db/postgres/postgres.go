// Package postgres implements the Seedora driver for PostgreSQL and the engines
// that speak its wire protocol — CockroachDB, YugabyteDB, Aurora Postgres.
//
// Everything is read from the catalog rather than from information_schema where
// the two differ, because information_schema hides exactly the things seeding
// needs: which columns are identity, which types are enums, and what an enum's
// labels are.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/bakhod1r/seedora/internal/db"
	"github.com/bakhod1r/seedora/internal/ddl"
	"github.com/bakhod1r/seedora/internal/model"
)

func init() {
	db.Register(open, "postgres", "postgresql", "pgx", "cockroach", "cockroachdb", "yugabyte")
}

// Driver is a connected Postgres database.
type Driver struct {
	conn *pgx.Conn
	// cockroach is set when the server on the other end is CockroachDB rather
	// than Postgres. It speaks the same wire protocol and answers the same
	// catalog queries, but a handful of statements are spelled differently; the
	// flag is read only where that is true, so Postgres behaviour is untouched.
	cockroach bool
}

func open(ctx context.Context, dsn string) (db.Driver, error) {
	// Non-standard schemes are aliases for the same protocol; pgx only accepts
	// the two it knows.
	dsn = normalizeScheme(dsn)
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	d := &Driver{conn: conn}
	// One round trip at connect rather than a guess from the DSN scheme: the
	// same postgres:// URL reaches either engine, so only the server can say.
	var version string
	if err := conn.QueryRow(ctx, "SELECT version()").Scan(&version); err == nil {
		d.cockroach = strings.Contains(version, "CockroachDB")
		// YugabyteDB commits a COPY in batches of its own, outside the
		// enclosing transaction, so a rollback — a dry run, a failed seed —
		// left the rows behind. Zero turns the batching off.
		if strings.Contains(version, "-YB-") {
			if _, err := conn.Exec(ctx, "SET yb_default_copy_from_rows_per_transaction = 0"); err != nil {
				conn.Close(ctx)
				return nil, fmt.Errorf("disable yugabyte copy batching: %w", err)
			}
		}
	}
	return d, nil
}

func normalizeScheme(dsn string) string {
	for _, alias := range []string{"cockroachdb://", "cockroach://", "yugabyte://", "pgx://"} {
		if strings.HasPrefix(dsn, alias) {
			return "postgres://" + strings.TrimPrefix(dsn, alias)
		}
	}
	return dsn
}

// Name implements db.Driver.
func (d *Driver) Name() string { return "PostgreSQL" }

// History reads whatever a migration tool left behind. Postgres records no DDL
// history of its own: the catalog describes the schema as it is now, and past
// ALTERs are recoverable only from a tool's own bookkeeping table.
func (d *Driver) History(ctx context.Context) ([]model.Migration, error) {
	const q = `
SELECT table_name
FROM information_schema.tables
WHERE table_schema = ANY (current_schemas(false))`

	rows, err := d.conn.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	present := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		present[name] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return db.ReadHistory(ctx, model.QuoteIdent,
		func(table string) bool { return present[table] },
		func(ctx context.Context, query string) ([]map[string]any, error) {
			rows, err := d.conn.Query(ctx, query)
			if err != nil {
				return nil, err
			}
			defer rows.Close()

			var out []map[string]any
			for rows.Next() {
				values, err := rows.Values()
				if err != nil {
					return nil, err
				}
				row := make(map[string]any, len(values))
				for i, fd := range rows.FieldDescriptions() {
					row[string(fd.Name)] = values[i]
				}
				out = append(out, row)
			}
			return out, rows.Err()
		}), nil
}

// Dialect implements db.Driver.
func (d *Driver) Dialect() ddl.Dialect { return ddl.Postgres }

// Close implements db.Driver.
func (d *Driver) Close(ctx context.Context) error { return d.conn.Close(ctx) }

// Begin implements db.Driver.
func (d *Driver) Begin(ctx context.Context) (db.Tx, error) {
	tx, err := d.conn.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	return &Tx{tx: tx, cockroach: d.cockroach}, nil
}

// Introspect reads tables, columns, keys, and enum types in four queries rather
// than one per table: on a schema with a few hundred tables the round trips
// dominate everything else.
func (d *Driver) Introspect(ctx context.Context) (*model.Schema, error) {
	s := &model.Schema{Enums: map[string]model.Values{}}

	if err := d.loadEnums(ctx, s); err != nil {
		return nil, err
	}
	byName, err := d.loadColumns(ctx, s)
	if err != nil {
		return nil, err
	}
	if err := d.loadConstraints(ctx, byName); err != nil {
		return nil, err
	}
	if err := d.loadUniqueIndexes(ctx, byName); err != nil {
		return nil, err
	}
	if err := d.loadIndexes(ctx, byName); err != nil {
		return nil, err
	}
	if err := d.loadChecks(ctx, byName); err != nil {
		return nil, err
	}
	if err := d.loadCounts(ctx, s); err != nil {
		return nil, err
	}
	return s, nil
}

func (d *Driver) loadEnums(ctx context.Context, s *model.Schema) error {
	const q = `
SELECT t.typname, e.enumlabel
FROM pg_type t
JOIN pg_enum e ON e.enumtypid = t.oid
JOIN pg_namespace n ON n.oid = t.typnamespace
WHERE n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast', 'crdb_internal', 'pg_extension')
ORDER BY t.typname, e.enumsortorder`
	rows, err := d.conn.Query(ctx, q)
	if err != nil {
		return fmt.Errorf("read enum types: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var typ, label string
		if err := rows.Scan(&typ, &label); err != nil {
			return err
		}
		s.Enums[typ] = append(s.Enums[typ], label)
	}
	return rows.Err()
}

// loadColumns reads every ordinary table and its columns. Views, materialised
// views, foreign tables, and partitions of a partitioned table are excluded:
// none of them is a thing you insert seed rows into directly.
func (d *Driver) loadColumns(ctx context.Context, s *model.Schema) (map[string]*model.Table, error) {
	const q = `
SELECT n.nspname,
       c.relname,
       a.attname,
       t.typname,
       format_type(a.atttypid, a.atttypmod),
       NOT a.attnotnull                          AS nullable,
       (a.atthasdef OR a.attidentity <> '')      AS has_default,
       a.attgenerated <> ''                      AS generated,
       t.typtype = 'e'                           AS is_enum,
       a.attnum,
       pg_table_is_visible(c.oid)                AS visible
FROM pg_attribute a
JOIN pg_class c      ON c.oid = a.attrelid
JOIN pg_namespace n  ON n.oid = c.relnamespace
JOIN pg_type t       ON t.oid = a.atttypid
WHERE c.relkind IN ('r', 'p')
  -- IS NOT TRUE rather than NOT, because a wire-compatible engine may leave
  -- this column NULL rather than false, and NOT NULL is NULL — which drops
  -- every table from the result. On Postgres the two spellings agree.
  AND c.relispartition IS NOT TRUE
  AND a.attnum > 0
  AND NOT a.attisdropped
  AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast', 'crdb_internal', 'pg_extension')
ORDER BY n.nspname, c.relname, a.attnum`

	rows, err := d.conn.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("read columns: %w", err)
	}
	defer rows.Close()

	// Tables are keyed by name everywhere after this (the plan, foreign keys,
	// the UI), so two schemas with a table of the same name cannot both be
	// kept: their columns and constraints would merge into one table that does
	// not exist. The one kept is the one an unqualified name resolves to — the
	// table visible on the search_path — or, if neither is, the first by
	// schema name. The others are left out rather than corrupted.
	type colRow struct {
		ns, table string
		visible   bool
		col       *model.Column
	}
	var all []colRow
	winner := map[string]string{} // table name -> schema kept
	winnerVisible := map[string]bool{}
	for rows.Next() {
		var (
			ns, table, col, typ, native             string
			nullable, hasDefault, generated, isEnum bool
			attnum                                  int16
			visible                                 bool
		)
		if err := rows.Scan(&ns, &table, &col, &typ, &native,
			&nullable, &hasDefault, &generated, &isEnum, &attnum, &visible); err != nil {
			return nil, err
		}
		c := &model.Column{
			Name:       col,
			Type:       typ,
			Native:     native,
			Nullable:   nullable,
			HasDefault: hasDefault,
			Generated:  generated,
		}
		if isEnum {
			c.EnumType = typ
		}
		c.MaxLen, c.Precision, c.Scale = decorations(native)
		all = append(all, colRow{ns: ns, table: table, visible: visible, col: c})
		if cur, ok := winner[table]; !ok || (visible && !winnerVisible[table] && cur != ns) {
			winner[table], winnerVisible[table] = ns, visible
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	byName := map[string]*model.Table{}
	for _, r := range all {
		if winner[r.table] != r.ns {
			continue
		}
		t, ok := byName[r.table]
		if !ok {
			t = &model.Table{Schema: r.ns, Name: r.table}
			byName[r.table] = t
			s.Tables = append(s.Tables, t)
		}
		t.Columns = append(t.Columns, r.col)
	}
	return byName, nil
}

// owned returns the table kept under name if it lives in schema ns. Catalog
// rows for a same-named table in another schema must not reach it.
func owned(byName map[string]*model.Table, ns, name string) *model.Table {
	if t := byName[name]; t != nil && t.Schema == ns {
		return t
	}
	return nil
}

// loadConstraints marks primary keys, single-column unique constraints, and
// foreign keys. Multi-column unique constraints are read but not marked on the
// individual columns: uniqueness of a pair is not uniqueness of either half, and
// generating unique values per column would be both wrong and slower.
func (d *Driver) loadConstraints(ctx context.Context, byName map[string]*model.Table) error {
	const q = `
SELECT con.contype,
       n.nspname                                        AS table_schema,
       c.relname                                        AS table_name,
       a.attname                                        AS column_name,
       COALESCE(fn.nspname, '')                         AS ref_schema,
       COALESCE(fc.relname, '')                         AS ref_table,
       COALESCE(fa.attname, '')                         AS ref_column,
       cardinality(con.conkey)                          AS key_width
FROM pg_constraint con
JOIN pg_class c        ON c.oid = con.conrelid
JOIN pg_namespace n    ON n.oid = c.relnamespace
JOIN unnest(con.conkey) WITH ORDINALITY AS k(attnum, ord) ON TRUE
JOIN pg_attribute a    ON a.attrelid = con.conrelid AND a.attnum = k.attnum
LEFT JOIN pg_class fc  ON fc.oid = con.confrelid
LEFT JOIN pg_namespace fn ON fn.oid = fc.relnamespace
LEFT JOIN unnest(con.confkey) WITH ORDINALITY AS fk(attnum, ord)
       ON fk.ord = k.ord
LEFT JOIN pg_attribute fa
       ON fa.attrelid = con.confrelid AND fa.attnum = fk.attnum
WHERE con.contype IN ('p', 'u', 'f')
  AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast', 'crdb_internal', 'pg_extension')
ORDER BY c.relname, con.conname, k.ord`

	rows, err := d.conn.Query(ctx, q)
	if err != nil {
		return fmt.Errorf("read constraints: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			ctype, ns, refNs                string
			table, column, refTable, refCol string
			width                           int32
		)
		if err := rows.Scan(&ctype, &ns, &table, &column, &refNs, &refTable, &refCol, &width); err != nil {
			return err
		}
		t := owned(byName, ns, table)
		if t == nil {
			continue
		}
		c := t.Column(column)
		if c == nil {
			continue
		}
		switch ctype {
		case "p":
			t.PrimaryKey = append(t.PrimaryKey, column)
			if width == 1 {
				c.Unique = true
			}
		case "u":
			if width == 1 {
				c.Unique = true
			}
		case "f":
			// A composite foreign key cannot be satisfied column by column, so
			// only single-column keys become a Ref. Composite keys stay
			// unmarked and the user maps them explicitly.
			// A key into a same-named table that was left out would resolve
			// by name to the wrong one; it stays unmarked for the user to map.
			if width == 1 && refTable != "" && owned(byName, refNs, refTable) != nil {
				c.FK = &model.Ref{Table: refTable, Column: refCol}
			}
		}
	}
	return rows.Err()
}

// loadUniqueIndexes marks columns held unique by an index rather than by a
// constraint.
//
// Postgres has two ways to say the same thing. `UNIQUE` on a column is a
// constraint with an index behind it; `CREATE UNIQUE INDEX` is the index alone,
// and pg_constraint knows nothing about it. Both enforce uniqueness identically,
// and a seeder that only reads the first will happily generate duplicates and
// then fail at the insert. `ALTER TABLE ADD CONSTRAINT` is not usable on a
// table with rows in every case, so the index is the spelling Seedora itself
// writes — which makes reading it back the other half of that decision.
//
// Partial and expression indexes count. A partial unique index constrains fewer
// rows than a total one, so generating every value distinct satisfies it: the
// seeder is over-strict, never wrong, and skipping these produced duplicates on
// exactly the schemas that lean on them hardest. An index over `lower(col)`
// constrains the folded value, which raw distinctness does not deliver — "Bob"
// and "bob" are two values and one key.
// loadIndexes records every index on the table, which is a different question
// from loadUniqueIndexes above: that one asks what constrains a generator, this
// one asks what a load has to maintain while it writes.
//
// Nothing is dropped and nothing is rebuilt. The statement that recreates each
// index comes from pg_get_indexdef, so the advice can quote the engine's own
// spelling rather than a reconstruction of it.
func (d *Driver) loadIndexes(ctx context.Context, byName map[string]*model.Table) error {
	const q = `
SELECT c.relname                     AS table_name,
       ic.relname                    AS index_name,
       i.indisunique,
       i.indisprimary,
       pg_get_indexdef(i.indexrelid) AS indexdef,
       COALESCE(array_agg(a.attname ORDER BY k.ord) FILTER (WHERE a.attname IS NOT NULL), '{}') AS columns
FROM pg_index i
JOIN pg_class c      ON c.oid = i.indrelid
JOIN pg_class ic     ON ic.oid = i.indexrelid
JOIN pg_namespace n  ON n.oid = c.relnamespace
LEFT JOIN LATERAL unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord) ON true
LEFT JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
WHERE n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast', 'crdb_internal', 'pg_extension')
GROUP BY c.relname, ic.relname, i.indisunique, i.indisprimary, i.indexrelid
ORDER BY c.relname, ic.relname`

	rows, err := d.conn.Query(ctx, q)
	if err != nil {
		return fmt.Errorf("read indexes: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var table, index, def string
		var unique, primary bool
		var columns []string
		if err := rows.Scan(&table, &index, &unique, &primary, &def, &columns); err != nil {
			return err
		}
		t, ok := byName[table]
		if !ok {
			continue
		}
		t.Indexes = append(t.Indexes, &model.Index{
			Name: index, Columns: columns, Unique: unique, Primary: primary, Def: def,
		})
	}
	return rows.Err()
}

func (d *Driver) loadUniqueIndexes(ctx context.Context, byName map[string]*model.Table) error {
	const q = `
SELECT n.nspname                                        AS table_schema,
       c.relname                                        AS table_name,
       pg_get_indexdef(i.indexrelid)                    AS indexdef,
       COALESCE(pg_get_expr(i.indpred, i.indrelid), '') AS predicate
FROM pg_index i
JOIN pg_class c     ON c.oid = i.indrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE i.indisunique
  AND i.indnkeyatts = 1
  AND NOT i.indisprimary
  AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast', 'crdb_internal', 'pg_extension')`

	rows, err := d.conn.Query(ctx, q)
	if err != nil {
		return fmt.Errorf("read unique indexes: %w", err)
	}
	defer rows.Close()

	// predicates accumulates every partial-index predicate per table: a column
	// is only reliably NULL for live rows if every predicate agrees it is.
	predicates := map[string][]string{}

	for rows.Next() {
		var ns, table, def, predicate string
		if err := rows.Scan(&ns, &table, &def, &predicate); err != nil {
			return err
		}
		t := owned(byName, ns, table)
		if t == nil {
			continue
		}
		if predicate != "" {
			predicates[table] = append(predicates[table], predicate)
		}
		column, fold, ok := indexKeyColumn(def)
		if !ok {
			// An expression this parser does not recognise — a coalesce, a cast,
			// a function of the schema's own. Leaving the column unmarked keeps
			// generation as it was rather than guessing at the key's shape.
			continue
		}
		if c := t.Column(column); c != nil {
			c.Unique = true
			if fold {
				c.UniqueFold = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for table, preds := range predicates {
		t := byName[table]
		if t == nil {
			continue
		}
		for _, col := range alwaysNullColumns(preds) {
			if c := t.Column(col); c != nil && c.Nullable {
				c.AlwaysNull = true
			}
		}
	}
	return nil
}

// loadChecks reads the table's CHECK constraints.
//
// They are read even though most cannot be satisfied by per-column generation,
// because not knowing is the worse outcome: the seeder produces a value the
// constraint forbids, the database rejects the batch, and a run that took
// minutes to reach that point dies at the write with nothing to show. Read here,
// a single-column regex check becomes a pattern generator, and everything else
// is reported at planning time — before a row is generated.
func (d *Driver) loadChecks(ctx context.Context, byName map[string]*model.Table) error {
	const q = `
SELECT n.nspname                             AS table_schema,
       c.relname                             AS table_name,
       con.conname                           AS name,
       pg_get_expr(con.conbin, con.conrelid) AS expr,
       COALESCE(
         (SELECT array_agg(a.attname ORDER BY a.attnum)
          FROM pg_attribute a
          WHERE a.attrelid = con.conrelid AND a.attnum = ANY(con.conkey)),
         '{}') AS columns
FROM pg_constraint con
JOIN pg_class c     ON c.oid = con.conrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE con.contype = 'c'
  AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast', 'crdb_internal', 'pg_extension')
ORDER BY c.relname, con.conname`

	rows, err := d.conn.Query(ctx, q)
	if err != nil {
		return fmt.Errorf("read check constraints: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var ns, table, name, expr string
		var cols []string
		if err := rows.Scan(&ns, &table, &name, &expr, &cols); err != nil {
			return err
		}
		t := owned(byName, ns, table)
		if t == nil {
			continue
		}
		// A NOT NULL spelled as a check adds nothing the column does not
		// already say, and carrying it would mark the column as constrained in
		// a way the planner cannot satisfy.
		if len(cols) == 1 && isNotNullCheck(expr) {
			continue
		}
		t.Checks = append(t.Checks, &model.Check{Name: name, Expr: expr, Columns: cols})
	}
	return rows.Err()
}

func isNotNullCheck(expr string) bool {
	_, wantNull, ok := nullTest(expr)
	return ok && !wantNull
}

// loadCounts uses the planner's row estimate rather than COUNT(*). The number
// exists to answer "is this table empty, and what would truncating destroy",
// and an estimate answers that instantly on a table where COUNT(*) would take
// minutes. An estimate of -1 means the table has never been analysed, which is
// itself a strong hint that it is empty.
func (d *Driver) loadCounts(ctx context.Context, s *model.Schema) error {
	const q = `
SELECT n.nspname, c.relname, GREATEST(c.reltuples, 0)::bigint
FROM pg_class c
JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p')
  AND n.nspname NOT IN ('pg_catalog', 'information_schema', 'pg_toast', 'crdb_internal', 'pg_extension')`
	rows, err := d.conn.Query(ctx, q)
	if err != nil {
		return fmt.Errorf("read row estimates: %w", err)
	}
	defer rows.Close()
	counts := map[string]int64{}
	for rows.Next() {
		var ns, name string
		var n int64
		if err := rows.Scan(&ns, &name, &n); err != nil {
			return err
		}
		counts[ns+"\x00"+name] = n
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, t := range s.Tables {
		t.ExistingRows = counts[t.Schema+"\x00"+t.Name]
	}
	return nil
}

// decorations pulls the length, precision, and scale out of a rendered type such
// as "character varying(255)" or "numeric(10,2)".
func decorations(native string) (maxLen, precision, scale int) {
	open := strings.IndexByte(native, '(')
	if open < 0 || !strings.HasSuffix(native, ")") {
		return 0, 0, 0
	}
	body := native[open+1 : len(native)-1]
	parts := strings.Split(body, ",")
	first := atoi(strings.TrimSpace(parts[0]))
	base := strings.ToLower(strings.TrimSpace(native[:open]))
	switch {
	case strings.Contains(base, "char"):
		return first, 0, 0
	case strings.Contains(base, "numeric"), strings.Contains(base, "decimal"):
		if len(parts) > 1 {
			return 0, first, atoi(strings.TrimSpace(parts[1]))
		}
		return 0, first, 0
	}
	return 0, 0, 0
}

func atoi(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0
		}
		n = n*10 + int(s[i]-'0')
	}
	return n
}

// Tx is a Postgres seeding transaction.
type Tx struct {
	tx        pgx.Tx
	done      bool
	cockroach bool
	// pending holds the tables asked for but not yet truncated, in the order
	// they were asked for. See Truncate for why they are batched.
	pending []string
}

// Truncate implements db.Tx. RESTART IDENTITY resets the sequences behind serial
// columns, so a re-seed produces the same ids as the first run — which is what
// makes --seed reproducible across truncate-and-reseed cycles. CASCADE is
// required because a table with children cannot be truncated without it.
// CockroachDB has no RESTART IDENTITY: its TRUNCATE takes CASCADE alone, and
// the sequence behind a serial column keeps counting across a truncate. Ids are
// then not reproducible there, but the rows are.
// The tables are collected rather than emptied one statement at a time, and the
// whole batch goes out as a single TRUNCATE before the transaction does anything
// else. One statement is what the engines actually agree on: a CASCADE from a
// parent re-empties a child the seeder already named in its own right, and
// YugabyteDB rejects a relation truncated twice inside one transaction with
// `could not open file "base/<db>/0"` — the first truncate leaves it with no
// file node for the second to reopen. Naming every table in one statement means
// each is truncated exactly once. Postgres sees the same end state either way,
// and one round trip rather than one per table.
func (t *Tx) Truncate(ctx context.Context, tb *model.Table) error {
	q := tb.Qualified()
	for _, p := range t.pending {
		if p == q {
			return nil
		}
	}
	t.pending = append(t.pending, q)
	return nil
}

// flushTruncate empties everything Truncate was asked for. Every other method on
// the transaction calls it first, so the truncate lands before any read, write,
// or commit can observe the rows it removes.
func (t *Tx) flushTruncate(ctx context.Context) error {
	if len(t.pending) == 0 {
		return nil
	}
	list := strings.Join(t.pending, ", ")
	t.pending = nil

	stmt := "TRUNCATE TABLE " + list + " RESTART IDENTITY CASCADE"
	if t.cockroach {
		stmt = "TRUNCATE TABLE " + list + " CASCADE"
	}
	if _, err := t.tx.Exec(ctx, stmt); err != nil {
		return fmt.Errorf("truncate %s: %w", list, err)
	}
	return nil
}

// Exec implements db.Tx. The schema editor renders its own SQL and applies it
// here, inside the transaction it can still roll back.
func (t *Tx) Exec(ctx context.Context, sql string) error {
	if err := t.flushTruncate(ctx); err != nil {
		return err
	}
	if _, err := t.tx.Exec(ctx, sql); err != nil {
		return fmt.Errorf("exec: %w", err)
	}
	return nil
}

// Insert implements db.Tx using COPY — one COPY for the whole table, however
// many rows it holds.
//
// This is the cheapest thing the server can be asked to do: a single statement,
// a single parse, one pass through the wire protocol, and no per-row round trip.
// pgx pulls rows through CopyFromSource as fast as the socket drains, so the
// database is never waiting on the generator and the generator is never waiting
// on the database. An INSERT per batch would cost a statement per batch and put
// the two in lockstep.
func (t *Tx) Insert(ctx context.Context, tb *model.Table, cols []string, rows db.Source) (int64, error) {
	if err := t.flushTruncate(ctx); err != nil {
		return 0, err
	}
	if len(cols) == 0 {
		return 0, nil
	}
	ident := pgx.Identifier{tb.Name}
	if tb.Schema != "" {
		ident = pgx.Identifier{tb.Schema, tb.Name}
	}
	src := newPullSource(cols, rows)
	defer src.stop()

	n, err := t.tx.CopyFrom(ctx, ident, cols, src)
	if err != nil {
		// A generator failure surfaces here as a short stream, so its own error
		// is the more useful one to report.
		if gerr := rows.Err(); gerr != nil {
			return n, fmt.Errorf("generate rows for %s: %w", tb.Name, gerr)
		}
		return n, fmt.Errorf("copy into %s: %w", tb.Name, decorate(err))
	}
	if gerr := rows.Err(); gerr != nil {
		return n, fmt.Errorf("generate rows for %s: %w", tb.Name, gerr)
	}
	return n, nil
}

// ReadKeys implements db.Tx. It reads inside the transaction on purpose: the
// parent rows it returns were written by this same uncommitted run, and any
// other connection would not see them.
func (t *Tx) ReadKeys(ctx context.Context, tb *model.Table, col string, limit int) ([]any, error) {
	if err := t.flushTruncate(ctx); err != nil {
		return nil, err
	}
	q := fmt.Sprintf("SELECT %s FROM %s WHERE %s IS NOT NULL LIMIT %d",
		model.QuoteIdent(col), tb.Qualified(), model.QuoteIdent(col), limit)
	rows, err := t.tx.Query(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("read keys from %s.%s: %w", tb.Name, col, err)
	}
	defer rows.Close()
	var out []any
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, err
		}
		if len(vals) > 0 {
			out = append(out, vals[0])
		}
	}
	return out, rows.Err()
}

// MaxValue implements db.Tx.
func (t *Tx) MaxValue(ctx context.Context, tb *model.Table, col string) (int64, bool, error) {
	if err := t.flushTruncate(ctx); err != nil {
		return 0, false, err
	}
	q := fmt.Sprintf("SELECT max(%s) FROM %s", model.QuoteIdent(col), tb.Qualified())
	var v *int64
	if err := t.tx.QueryRow(ctx, q).Scan(&v); err != nil {
		return 0, false, fmt.Errorf("read max of %s.%s: %w", tb.Name, col, err)
	}
	if v == nil {
		return 0, false, nil
	}
	return *v, true, nil
}

// Commit implements db.Tx.
func (t *Tx) Commit(ctx context.Context) error {
	if t.done {
		return nil
	}
	// A truncate nobody followed with a write is still a truncate that was
	// asked for, and committing without it would silently leave the rows.
	if err := t.flushTruncate(ctx); err != nil {
		return err
	}
	t.done = true
	return t.tx.Commit(ctx)
}

// Rollback implements db.Tx. It is safe to call after Commit so the seeder can
// defer it without tracking which path it took.
func (t *Tx) Rollback(ctx context.Context) error {
	if t.done {
		return nil
	}
	t.done = true
	err := t.tx.Rollback(ctx)
	if err == pgx.ErrTxClosed {
		return nil
	}
	return err
}

// pullSource adapts a push-style row sequence to pgx's pull-style
// CopyFromSource. iter.Pull does the inversion with a coroutine rather than a
// goroutine and a channel, so there is no per-row synchronisation on the hot
// path — which matters, because this path runs once per row of the entire seed.
type pullSource struct {
	cols []string
	next func() (map[string]any, bool)
	stop func()
	row  map[string]any
	buf  []any
}

func newPullSource(cols []string, src db.Source) *pullSource {
	next, stop := iter.Pull(src.Rows())
	return &pullSource{
		cols: cols,
		next: next,
		stop: stop,
		buf:  make([]any, len(cols)),
	}
}

func (s *pullSource) Next() bool {
	row, ok := s.next()
	s.row = row
	return ok
}

func (s *pullSource) Values() ([]any, error) {
	for j, c := range s.cols {
		// A missing key is a NULL, which is how a column the plan skips reaches
		// the database as its own default rather than as a zero value.
		s.buf[j] = s.row[c]
	}
	return s.buf, nil
}

// Err is pgx's error hook. Generation errors are reported by Insert from the
// Source itself, so there is nothing to add here.
func (s *pullSource) Err() error { return nil }

// decorate turns a bare Postgres error into one that names the constraint or
// column at fault. COPY reports a violation without saying which row, and the
// detail field is usually the only thing that identifies it.
func decorate(err error) error {
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return err
	}
	parts := []string{pg.Message}
	if pg.Detail != "" {
		parts = append(parts, pg.Detail)
	}
	if pg.ColumnName != "" {
		parts = append(parts, "column "+pg.ColumnName)
	}
	if pg.ConstraintName != "" {
		parts = append(parts, "constraint "+pg.ConstraintName)
	}
	return fmt.Errorf("%s", strings.Join(parts, "; "))
}
