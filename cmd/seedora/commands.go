package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/bakhod1r/seedora/internal/config"
	"github.com/bakhod1r/seedora/internal/db"
	"github.com/bakhod1r/seedora/internal/ddl"
	"github.com/bakhod1r/seedora/internal/export"
	"github.com/bakhod1r/seedora/internal/model"
	"github.com/bakhod1r/seedora/internal/plan"
	"github.com/bakhod1r/seedora/internal/seed"
	"github.com/bakhod1r/seedora/internal/spec"
	"github.com/bakhod1r/seedora/internal/ui"
)

// cmdUI starts the mapping editor. A DSN is optional: without one the page opens
// on its connect screen, which is the path someone who just installed Seedora
// takes.
func cmdUI(ctx context.Context, args []string) error {
	f, err := parseFlags("seedora", args)
	if err != nil {
		return err
	}
	cfg, err := f.load()
	if err != nil {
		return err
	}

	var (
		driver db.Driver
		dsn    string
		schema *model.Schema
		p      *plan.Plan
		loaded bool
	)
	if _, err := cfg.Connection(); err == nil {
		d, resolved, err := connect(ctx, cfg)
		if err != nil {
			return err
		}
		defer d.Close(context.WithoutCancel(ctx))
		s, err := d.Introspect(ctx)
		if err != nil {
			return err
		}
		p, loaded, err = spec.LoadOrInfer(cfg.ConfigPath, s)
		if err != nil {
			return err
		}
		driver, dsn, schema = d, resolved, s
	}

	// A fresh secret every launch: the printed link carries it, and without it
	// nothing on this port answers — not another machine when bound to
	// 0.0.0.0, not another user on this one.
	token, err := newToken()
	if err != nil {
		return err
	}
	cfg.Token = token
	srv := ui.New(cfg, driver, dsn, schema, p, loaded)

	ln, err := net.Listen("tcp", cfg.Addr())
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Addr(), err)
	}
	url := "http://" + ln.Addr().String() + "/?token=" + token

	httpSrv := &http.Server{
		Handler: srv.Handler(),
		// The UI is a local page held open for as long as someone is editing;
		// a read timeout would be the only thing that could end that session.
		ReadHeaderTimeout: 10 * time.Second,
	}

	fmt.Printf("Seedora is at %s\n", url)
	fmt.Println("The link carries this launch's access token; it changes every run.")
	if driver != nil {
		fmt.Printf("Connected to %s · %s\n", driver.Name(), config.Redacted(dsn))
	} else {
		fmt.Println("No DSN given — enter one in the browser.")
	}
	open(url)

	errCh := make(chan error, 1)
	go func() { errCh <- httpSrv.Serve(ln) }()

	select {
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdown)
		_ = srv.Close(shutdown)
		fmt.Println("\nStopped.")
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// cmdRun executes a saved config with no UI. This is the CI path.
func cmdRun(ctx context.Context, args []string) error {
	return seedFromConfig(ctx, "seedora run", args, nil)
}

// cmdDump generates the same rows and writes them to files instead of into the
// database. The schema still comes from a real one, because the schema is what
// every generator is inferred from: this is "give me this data as files", not
// "seed without a database".
func cmdDump(ctx context.Context, args []string) error {
	return seedFromConfig(ctx, "seedora dump", args, func(f *flags, d db.Driver) (db.Driver, func(), error) {
		format, err := export.ParseFormat(f.format)
		if err != nil {
			return nil, nil, err
		}
		dir := f.out
		if dir == "" {
			dir = "./seedora-data"
		}
		w, err := export.New(d, dir, format)
		if err != nil {
			return nil, nil, err
		}
		return w, func() {
			files := w.Files()
			if len(files) == 0 {
				return
			}
			// Listed in the order they were written, which is parents before
			// children — the order they have to be loaded back in.
			fmt.Printf("Wrote %d file(s) to %s, in load order:\n", len(files), dir)
			for _, path := range files {
				fmt.Println("  " + filepath.Base(path))
			}
		}, nil
	})
}

// seedFromConfig is the body both of them share: resolve the config, connect,
// introspect, apply migrations, load or infer the plan, and run.
//
// destination optionally wraps the driver, which is how dump redirects the
// write without a second copy of any of the above. It returns the driver to
// use and something to print at the end.
func seedFromConfig(
	ctx context.Context,
	name string,
	args []string,
	destination func(*flags, db.Driver) (db.Driver, func(), error),
) error {
	f, err := parseFlags(name, args)
	if err != nil {
		return err
	}
	cfg, err := f.load()
	if err != nil {
		return err
	}

	d, dsn, err := connect(ctx, cfg)
	if err != nil {
		return err
	}
	defer d.Close(context.WithoutCancel(ctx))

	s, err := d.Introspect(ctx)
	if err != nil {
		return err
	}
	// A branch that adds tables leaves the database behind the repository, and
	// there is nothing to seed in a table that does not exist yet. Creating the
	// missing ones first is what makes `seedora run` work on a fresh checkout.
	if cfg.Migrations != "" {
		s, err = applyMigrations(ctx, d, s, cfg.Migrations, f.quiet)
		if err != nil {
			return err
		}
	}
	p, loaded, err := spec.LoadOrInfer(cfg.ConfigPath, s)
	if err != nil {
		return err
	}
	if !loaded {
		fmt.Fprintf(os.Stderr,
			"no %s — seeding from inferred generators. Run `seedora scan` to write one.\n",
			cfg.ConfigPath)
	}

	// Wrapped after introspection and after the migrations, both of which are
	// the real database's job. Only the write is redirected.
	listFiles := func() {}
	if destination != nil {
		wrapped, done, err := destination(f, d)
		if err != nil {
			return err
		}
		d = wrapped
		if done != nil {
			listFiles = done
		}
		fmt.Printf("Generating from %s · %s\n", d.Name(), config.Redacted(dsn))
	} else {
		fmt.Printf("Seeding %s · %s\n", d.Name(), config.Redacted(dsn))
	}

	// Said before the run rather than after it: the point of the advice is that
	// somebody may want to act on it, and after the load there is nothing left
	// to decide. It is a note, not a prompt — the run goes ahead either way.
	if !f.quiet && destination == nil && !cfg.DryRun {
		reportIndexAdvice(plan.Advise(s, p, cfg.Rows))
	}

	res, err := seed.Run(ctx, d, s, p, seed.Options{
		Seed:     cfg.Seed,
		Locale:   cfg.Locale,
		Rows:     cfg.Rows,
		Batch:    cfg.Batch,
		Truncate: cfg.Truncate,
		Append:   cfg.Append,

		AppendUniqueCap: cfg.AppendUniqueCap,
		TxPerTable:      cfg.TxPerTable,

		DryRun:   cfg.DryRun,
		Progress: progressPrinter(f.quiet),
	})
	if err != nil {
		return err
	}
	report(res)
	listFiles()
	return nil
}

// reportIndexAdvice names the indexes a large run maintains on every row, and
// prints the pair of statements that would drop and rebuild one.
//
// It never runs either, and there is no flag that would. An index Seedora did
// not create is not Seedora's to drop: the rebuild can cost more than the load
// it saved, a concurrent reader may be relying on it, and on several engines a
// dropped index cannot be recovered from anything this tool holds. What it can
// do honestly is point.
func reportIndexAdvice(advice []plan.IndexAdvice) {
	if len(advice) == 0 {
		return
	}
	fmt.Fprintf(os.Stderr, "\n%d secondary index(es) will be maintained during this run:\n", len(advice))
	for _, a := range advice {
		fmt.Fprintf(os.Stderr, "  %s\n", a.Describe())
		drop, create := a.Statements()
		if create == "" {
			// Without a rebuild statement the advice is half a suggestion, and
			// the missing half is the one that matters.
			fmt.Fprintf(os.Stderr, "      %s   (no rebuild statement available from this engine — "+
				"copy the index definition before dropping it)\n", drop)
			continue
		}
		fmt.Fprintf(os.Stderr, "      %s\n      …run, then: %s\n", drop, create)
	}
	fmt.Fprintf(os.Stderr, "Seedora does not drop them: that is a decision about your database, "+
		"not about this load.\n\n")
}

// applyMigrations reads a project's migration files and creates the tables the
// database does not have, then re-introspects so everything downstream sees the
// database as it now is.
//
// It is not a migration runner: it records nothing, runs no down migrations,
// and touches no table that already exists. What it does is close the gap
// between a schema that lives in the repository and a development database
// that has not caught up with it.
func applyMigrations(ctx context.Context, d db.Driver, s *model.Schema, path string, quiet bool) (*model.Schema, error) {
	changes, files, err := ddl.Scan(path)
	if err != nil {
		return nil, err
	}
	missing, existing := ddl.Missing(s, changes)
	if !quiet {
		fmt.Printf("Read %d migration file(s) from %s · %d table(s), %d already in the database\n",
			len(files), path, len(changes), len(existing))
	}
	if len(missing) == 0 {
		return s, nil
	}

	stmts, err := ddl.Plan(d.Dialect(), s, missing)
	if err != nil {
		return nil, err
	}
	tx, err := d.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	for _, stmt := range stmts {
		if err := tx.Exec(ctx, stmt); err != nil {
			return nil, fmt.Errorf("%s: %w", firstLine(stmt), err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	if !quiet {
		names := make([]string, 0, len(missing))
		for _, c := range missing {
			names = append(names, c.Table)
		}
		fmt.Printf("Created %d table(s): %s\n", len(names), strings.Join(names, ", "))
	}
	return d.Introspect(ctx)
}

// firstLine keeps an error about a failed statement to one line: the statement
// is a formatted CREATE TABLE and the whole of it in an error message buries
// what the database said.
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i] + " …"
	}
	return s
}

// cmdScan introspects a schema and writes a starter config. Re-running it over
// an existing file keeps every override and adds only what is new.
func cmdScan(ctx context.Context, args []string) error {
	f, err := parseFlags("seedora scan", args)
	if err != nil {
		return err
	}
	cfg, err := f.load()
	if err != nil {
		return err
	}
	out := f.out
	if out == "" {
		out = cfg.ConfigPath
	}

	d, _, err := connect(ctx, cfg)
	if err != nil {
		return err
	}
	defer d.Close(context.WithoutCancel(ctx))

	s, err := d.Introspect(ctx)
	if err != nil {
		return err
	}
	p, loaded, err := spec.LoadOrInfer(out, s)
	if err != nil {
		return err
	}
	if err := spec.Save(out, p, s); err != nil {
		return err
	}

	tables, columns, unsure := 0, 0, 0
	for _, tp := range p.Tables {
		tables++
		for _, cp := range tp.Columns {
			columns++
			if cp.Confidence == plan.Low {
				unsure++
			}
		}
	}
	verb := "Wrote"
	if loaded {
		verb = "Updated"
	}
	fmt.Printf("%s %s · %d tables, %d columns\n", verb, out, tables, columns)
	if unsure > 0 {
		fmt.Printf("%d columns could not be inferred confidently — run `seedora` to review them.\n", unsure)
	}
	reportUnenforced(p, s)
	return nil
}

// reportUnenforced names the CHECK constraints generation cannot promise to
// satisfy. Printed rather than returned as an error: the run may well produce
// data that satisfies them, and the point is that the user hears it before the
// load rather than from a rejected batch halfway through one.
func reportUnenforced(p *plan.Plan, s *model.Schema) {
	unenforced := p.UnenforcedChecks(s)
	if len(unenforced) == 0 {
		return
	}
	fmt.Printf("\n%d CHECK constraints are not enforced by generation:\n", len(unenforced))
	for _, c := range unenforced {
		fmt.Println("  " + c)
	}
	fmt.Println("Set the columns they cover explicitly, or expect the database to reject rows.")
}

// cmdValidate checks a config against the live schema and exits non-zero if it
// does not fit, which is what makes it useful in a pre-commit hook or CI.
func cmdValidate(ctx context.Context, args []string) error {
	f, err := parseFlags("seedora validate", args)
	if err != nil {
		return err
	}
	cfg, err := f.load()
	if err != nil {
		return err
	}

	p, err := spec.Load(cfg.ConfigPath)
	if err != nil {
		return err
	}

	d, _, err := connect(ctx, cfg)
	if err != nil {
		return err
	}
	defer d.Close(context.WithoutCancel(ctx))

	s, err := d.Introspect(ctx)
	if err != nil {
		return err
	}

	problems := p.Validate(s)
	if len(problems) == 0 {
		fmt.Printf("%s is valid against %s\n", cfg.ConfigPath, d.Name())
		reportUnenforced(p, s)
		return nil
	}
	for _, e := range problems {
		fmt.Fprintln(os.Stderr, "  "+e.Error())
	}
	return fmt.Errorf("%d problems in %s", len(problems), cfg.ConfigPath)
}

// progressPrinter writes a single rewriting line, so a long run shows movement
// without scrolling a terminal full of it.
func progressPrinter(quiet bool) func(seed.Progress) {
	if quiet {
		return nil
	}
	var last time.Time
	return func(p seed.Progress) {
		// Throttled: the callback fires per batch, and a terminal repaint per
		// batch is slower than the work it reports on.
		if time.Since(last) < 100*time.Millisecond && p.Written < p.Total {
			return
		}
		last = time.Now()
		pct := 0
		if p.Total > 0 {
			pct = p.Written * 100 / p.Total
		}
		fmt.Printf("\r  [%d/%d] %-24s %s / %s (%d%%)   ",
			p.TableIndex+1, p.TableCount, p.Table,
			human(int64(p.Written)), human(int64(p.Total)), pct)
		if p.Written >= p.Total {
			fmt.Println()
		}
	}
}

func report(r *seed.Result) {
	verb := "Seeded"
	if r.DryRun {
		verb = "Validated"
	}
	fmt.Printf("\n%s %s rows in %s", verb, human(r.Rows), r.Duration.Round(time.Millisecond))
	if rate := r.RowsPerSecond(); rate > 0 {
		fmt.Printf(" · %s rows/s", human(int64(rate)))
	}
	fmt.Printf("\nSeed %d — pass --seed %d to reproduce this exactly.\n", r.Seed, r.Seed)
	if r.DryRun {
		if r.Verified {
			fmt.Println("Every row was written and rolled back: the database " +
				"accepted them, constraints and all. Nothing was kept.")
		} else {
			fmt.Println("Nothing was written. This engine cannot undo a write, so " +
				"the rows were generated and discarded rather than offered to the " +
				"database — no constraint it enforces was checked.")
		}
	}
}

// human formats a count with thousands separators.
func human(n int64) string {
	s := fmt.Sprint(n)
	if len(s) <= 3 {
		return s
	}
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	return string(out)
}

// open launches the default browser. A failure is not an error: the URL is
// already on stdout, and a headless machine has no browser to launch.
func open(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}

// newToken returns a random URL-safe access token.
func newToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
