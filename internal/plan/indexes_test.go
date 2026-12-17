package plan

import (
	"strings"
	"testing"

	"github.com/bakhod1r/seedora/internal/model"
)

func withIndexes(rows int, idx ...*model.Index) (*model.Schema, *Plan) {
	t := &model.Table{
		Name:       "events",
		PrimaryKey: []string{"id"},
		Columns:    []*model.Column{col("id", "bigint", 0), col("email", "varchar", 120)},
		Indexes:    idx,
	}
	s := &model.Schema{Tables: []*model.Table{t}}
	p := Infer(s)
	p.Tables["events"].Rows = rows
	return s, p
}

// The two an advisory must never name. A unique index is what the run relies on
// to catch a collision: dropping it turns a failed insert into a duplicate row
// nobody notices. A primary key is not a performance decision at all.
func TestAdviseNeverNamesAUniqueOrPrimaryIndex(t *testing.T) {
	s, p := withIndexes(500_000,
		&model.Index{Name: "events_pkey", Columns: []string{"id"}, Unique: true, Primary: true},
		&model.Index{Name: "events_email_key", Columns: []string{"email"}, Unique: true},
		&model.Index{Name: "events_email_idx", Columns: []string{"email"}},
	)

	got := Advise(s, p, 0)
	if len(got) != 1 {
		t.Fatalf("advised on %d indexes, want the one ordinary index: %+v", len(got), got)
	}
	if got[0].Index.Name != "events_email_idx" {
		t.Errorf("advised on %s", got[0].Index.Name)
	}
}

// Below the threshold the rebuild costs more than the load it saves, and the
// advice would appear on every small run — which is how a useful warning
// becomes one people stop reading.
func TestAdviseStaysQuietOnASmallRun(t *testing.T) {
	s, p := withIndexes(1000, &model.Index{Name: "events_email_idx", Columns: []string{"email"}})
	if got := Advise(s, p, 0); len(got) != 0 {
		t.Errorf("advised on a 1000-row run: %+v", got)
	}
}

// `--rows` replaces every table's count, so it is what the advice has to be
// measured against — otherwise a big run over a small plan says nothing.
func TestAdviseFollowsTheRowsOverride(t *testing.T) {
	s, p := withIndexes(1000, &model.Index{Name: "events_email_idx", Columns: []string{"email"}})
	got := Advise(s, p, 500_000)
	if len(got) != 1 {
		t.Fatalf("a --rows 500000 run advised on %d indexes", len(got))
	}
	if got[0].Rows != 500_000 {
		t.Errorf("the advice quotes %d rows, want the override", got[0].Rows)
	}
}

// A table nobody is seeding has nothing to advise about, whatever it carries.
func TestAdviseIgnoresATableWithNoRowsPlanned(t *testing.T) {
	s, p := withIndexes(0, &model.Index{Name: "events_email_idx", Columns: []string{"email"}})
	if got := Advise(s, p, 0); len(got) != 0 {
		t.Errorf("advised on a table with no rows planned: %+v", got)
	}
}

// The rebuild statement is the engine's own. Where the driver could not read
// one, the advice says so rather than reconstructing it from the column list:
// a statement that quietly loses a prefix length or a partial predicate is
// worse than none, because it looks like it worked.
func TestStatementsQuoteTheEngineOrSayNothing(t *testing.T) {
	s, p := withIndexes(500_000,
		&model.Index{
			Name: "events_email_idx", Columns: []string{"email"},
			Def: "CREATE INDEX events_email_idx ON public.events USING btree (email)",
		},
		&model.Index{Name: "no_def_idx", Columns: []string{"email"}},
	)
	got := Advise(s, p, 0)
	if len(got) != 2 {
		t.Fatalf("want both indexes advised, got %d", len(got))
	}

	byName := map[string]IndexAdvice{}
	for _, a := range got {
		byName[a.Index.Name] = a
	}

	drop, create := byName["events_email_idx"].Statements()
	if !strings.Contains(drop, "events_email_idx") || !strings.HasSuffix(drop, ";") {
		t.Errorf("drop statement is %q", drop)
	}
	if !strings.HasPrefix(create, "CREATE INDEX events_email_idx") || !strings.HasSuffix(create, ";") {
		t.Errorf("create statement is %q", create)
	}

	if _, create := byName["no_def_idx"].Statements(); create != "" {
		t.Errorf("a rebuild statement was invented: %q", create)
	}
}

// The description has to carry the row count, since that is the whole reason
// the advice is worth reading.
func TestDescribeNamesTheTableAndTheCost(t *testing.T) {
	s, p := withIndexes(250_000, &model.Index{Name: "events_email_idx", Columns: []string{"email"}})
	got := Advise(s, p, 0)[0].Describe()
	for _, want := range []string{"events_email_idx", "events", "email", "250,000"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing from %q", want, got)
		}
	}
}
