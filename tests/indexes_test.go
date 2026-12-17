package tests

import (
	"strings"
	"testing"

	"github.com/bakhod1r/seedora/internal/model"
	"github.com/bakhod1r/seedora/internal/plan"
)

// Reading the indexes is what the advice rests on, and it is a catalog question
// every engine answers differently. This checks it against whichever engines
// the environment names, the same bargain the rest of this package strikes.
//
// Not every driver reads them. One that does not leaves the list empty and the
// advice is simply not offered, which is why this skips rather than fails on an
// engine with nothing to report — the promise is that what is reported is
// right, not that every engine reports.
func TestIndexesAreReadWithTheirKind(t *testing.T) {
	for _, tg := range targets(t) {
		t.Run(tg.name, func(t *testing.T) {
			users := table(t, tg.schema, "users")
			if len(users.Indexes) == 0 {
				t.Skip("this driver does not read indexes")
			}

			// email is UNIQUE in every spelling of the test schema, so whatever
			// index backs it must be marked unique — that is the flag the
			// advice uses to leave it alone.
			var unique, primary int
			for _, idx := range users.Indexes {
				if idx.Unique {
					unique++
				}
				if idx.Primary {
					primary++
				}
			}
			if unique == 0 {
				t.Errorf("no unique index reported on a table with a UNIQUE column: %v", names(users.Indexes))
			}

			// And none of them is advised on, however many rows are planned.
			p := plan.Infer(tg.schema)
			tablePlan(p, "users").Rows = 1_000_000
			for _, a := range plan.Advise(tg.schema, p, 0) {
				if a.Index.Unique || a.Index.Primary {
					t.Errorf("advised on %s, which is unique or the primary key", a.Index.Name)
				}
			}
		})
	}
}

// table finds a table whatever case the engine keeps its names in.
func table(t *testing.T, s *model.Schema, name string) *model.Table {
	t.Helper()
	if tb := s.Table(name); tb != nil {
		return tb
	}
	for _, tb := range s.Tables {
		if strings.EqualFold(tb.Name, name) {
			return tb
		}
	}
	t.Fatalf("introspection did not find %s", name)
	return nil
}

func names(idx []*model.Index) []string {
	out := make([]string, len(idx))
	for i, x := range idx {
		out[i] = x.Name
	}
	return out
}
