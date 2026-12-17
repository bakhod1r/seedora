package plan

import (
	"testing"

	"github.com/bakhod1r/seedora/internal/model"
)

func col(name, typ string, maxLen int) *model.Column {
	return &model.Column{Name: name, Type: typ, MaxLen: maxLen}
}

// A bare `name` means a person on a table of people and a label everywhere
// else. Getting this wrong is not subtle: a category called "Jacob Young" is
// the first thing anyone notices in a preview.
func TestAmbiguousNameFollowsTheTable(t *testing.T) {
	cases := []struct {
		table string
		want  string
	}{
		{"users", "name"},
		{"customers", "name"},
		{"employees", "name"},
		{"categories", "word"},
		{"products", "word"},
		{"tags", "word"},
		{"warehouses", "word"},
	}

	for _, c := range cases {
		tbl := &model.Table{Name: c.table, Columns: []*model.Column{col("name", "varchar", 80)}}
		cp := InferColumn(&model.Schema{Tables: []*model.Table{tbl}}, tbl, tbl.Columns[0])
		if cp.Generator != c.want {
			t.Errorf("%s.name: got %q, want %q (%s)", c.table, cp.Generator, c.want, cp.Why)
		}
		// Either way it is a guess, and the UI has to say so.
		if cp.Confidence != Low {
			t.Errorf("%s.name: want Low confidence, got %q", c.table, cp.Confidence)
		}
	}
}

// A qualified name is not ambiguous, and must not be rewritten on its way past.
func TestQualifiedNamesAreLeftAlone(t *testing.T) {
	tbl := &model.Table{Name: "categories", Columns: []*model.Column{
		col("first_name", "varchar", 50),
		col("email", "varchar", 120),
	}}
	s := &model.Schema{Tables: []*model.Table{tbl}}

	for _, c := range tbl.Columns {
		cp := InferColumn(s, tbl, c)
		if cp.Confidence != High {
			t.Errorf("%s: want High confidence, got %q (%s)", c.Name, cp.Confidence, cp.Why)
		}
	}
}

// An address column is a string to every classifier and a strict format to the
// engine: Postgres refuses a sentence in an `inet`, and Elasticsearch refuses
// one in an `ip` — per document, mid-run. Before this rule both were
// unrecognised types, which meant the column was skipped on Postgres and every
// document came out without the field on Elasticsearch.
func TestAnAddressColumnGetsAnAddress(t *testing.T) {
	for _, typ := range []string{"inet", "ip", "cidr", "IP"} {
		tbl := &model.Table{Name: "sessions", Columns: []*model.Column{col("source", typ, 0)}}
		cp := InferColumn(&model.Schema{Tables: []*model.Table{tbl}}, tbl, tbl.Columns[0])
		if cp.Generator != "ipv4" {
			t.Errorf("%s: got %q, want ipv4 (%s)", typ, cp.Generator, cp.Why)
		}
		if cp.Skip {
			t.Errorf("%s: the column would be left out of every row", typ)
		}
	}
}

// The sole primary key column is unique whether or not a unique index says so.
// A relational catalog usually carries the index and this changes nothing;
// where there is none — DynamoDB's key schema, a Redis key template, a document
// store — it is the only statement of uniqueness there is, and without it the
// generator repeats the key. A duplicate insert fails loudly on one engine and
// silently overwrites on a key-value store, which is how a run reports 500 rows
// and leaves 388 behind.
func TestASolePrimaryKeyIsUnique(t *testing.T) {
	tbl := &model.Table{
		Name:       "users",
		PrimaryKey: []string{"id"},
		Columns:    []*model.Column{col("id", "bigint", 0), col("email", "varchar", 120)},
	}
	s := &model.Schema{Tables: []*model.Table{tbl}}

	if cp := InferColumn(s, tbl, tbl.Columns[0]); !cp.Unique {
		t.Error("the primary key column was not made unique")
	}
	// And nothing else is: a column that merely sits next to a key has no
	// uniqueness to claim.
	if cp := InferColumn(s, tbl, tbl.Columns[1]); cp.Unique {
		t.Error("a non-key column was made unique")
	}

	// A compound key says nothing about either half on its own — the pair is
	// what is unique, and the seeder assigns those as pairs.
	pair := &model.Table{
		Name:       "memberships",
		PrimaryKey: []string{"tenant", "user_id"},
		Columns:    []*model.Column{col("tenant", "varchar", 40), col("user_id", "bigint", 0)},
	}
	ps := &model.Schema{Tables: []*model.Table{pair}}
	for _, c := range pair.Columns {
		if cp := InferColumn(ps, pair, c); cp.Unique {
			t.Errorf("%s: half of a compound key was made unique on its own", c.Name)
		}
	}
}
