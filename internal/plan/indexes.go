package plan

import (
	"fmt"
	"sort"
	"strings"

	"github.com/bakhod1r/seedora/internal/model"
)

// IndexAdvice reports the indexes a large run pays for on every row, so the
// person running it can decide whether to drop and rebuild them.
//
// It reports. It does not drop anything, and there is no flag that does. An
// index this tool did not create is not its to remove: the rebuild may take
// longer than the load it saved, a concurrent reader may depend on it, and on
// several engines the statement that recreates it cannot be recovered once it
// is gone. Naming them and rendering the pair of statements is the useful half
// and the safe half.
//
// Two kinds are never candidates. A unique index is what the run relies on to
// catch a collision — dropping it turns a failed insert into a duplicate row
// nobody notices — and a primary key is not a performance decision. Both are
// excluded whatever the row count.
type IndexAdvice struct {
	Table string
	Index *model.Index
	// Rows is the row count the advice was computed against, which is what
	// makes it worth acting on or not.
	Rows int
}

// adviseAbove is the row count below which dropping an index is not worth the
// rebuild. It is deliberately high: the cost of maintaining an index during a
// load is proportional to the rows written, and the cost of rebuilding it is
// paid once whatever the size. Below this the advice would be noise on every
// small run, which is how a useful warning becomes one people stop reading.
const adviseAbove = 100_000

// Advise returns the advice for a plan, ordered by table and then index name so
// two runs against the same database say the same thing in the same order.
//
// override is the run's `--rows`, which replaces every table's count and so has
// to be what the advice is measured against: without it, `--rows 150000` over a
// plan that says a thousand would be judged a small run and say nothing. Zero
// means no override.
func Advise(s *model.Schema, p *Plan, override int) []IndexAdvice {
	if s == nil || p == nil {
		return nil
	}
	var out []IndexAdvice
	for _, t := range s.Tables {
		tp := p.Tables[t.Name]
		if tp == nil {
			continue
		}
		rows := tp.Rows
		if override > 0 {
			rows = override
		}
		if rows < adviseAbove {
			continue
		}
		for _, idx := range t.Indexes {
			if idx.Unique || idx.Primary {
				continue
			}
			out = append(out, IndexAdvice{Table: t.Name, Index: idx, Rows: rows})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Table != out[j].Table {
			return out[i].Table < out[j].Table
		}
		return out[i].Index.Name < out[j].Index.Name
	})
	return out
}

// Statements renders the pair a person would run around the load: the drop, and
// the create that puts it back.
//
// The create is the engine's own spelling where the driver could read one. Where
// it could not, the second half is empty rather than reconstructed from the
// column list — a rebuild statement that silently loses a prefix length, a sort
// direction, or a partial predicate is worse than no statement at all, because
// it looks like it worked.
func (a IndexAdvice) Statements() (drop, create string) {
	drop = fmt.Sprintf("DROP INDEX %s;", model.QuoteIdent(a.Index.Name))
	if a.Index.Def != "" {
		create = strings.TrimSuffix(strings.TrimSpace(a.Index.Def), ";") + ";"
	}
	return drop, create
}

// Describe is the one-line form for a terminal: what the index is and what it
// costs, without pretending to know whether dropping it is right.
func (a IndexAdvice) Describe() string {
	where := a.Table
	if len(a.Index.Columns) > 0 {
		where += " (" + strings.Join(a.Index.Columns, ", ") + ")"
	}
	return fmt.Sprintf("%s on %s — maintained for every one of the %s rows",
		a.Index.Name, where, commas(a.Rows))
}

// commas groups a row count in threes, because six figures without separators
// is exactly the range where a reader miscounts the digits.
func commas(n int) string {
	s := fmt.Sprint(n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	lead := len(s) % 3
	if lead > 0 {
		b.WriteString(s[:lead])
	}
	for i := lead; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}
