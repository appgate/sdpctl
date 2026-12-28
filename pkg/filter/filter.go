// Package filter implements the include/exclude filtering used to select
// appliances (and appliance stats) from the '--include' and '--exclude' flags.
//
// A Filter is made of clauses. A clause is a set of key-value pairs, for
// example 'function=gateway,site=<site-id>', and it matches an item when any
// of its keys matches. A key matches when any of its values matches; multiple
// values for one key are separated by Delimiter, for example 'name=foo&bar'.
//
// An item is kept by a Filter when it matches every include clause and none
// of the exclude clauses.
package filter

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	log "github.com/sirupsen/logrus"
)

// Delimiter separates alternative values for a single key, e.g. 'name=foo&bar'.
const Delimiter = "&"

// ErrUnknownKey is returned by a Matcher for keys it can not filter on.
var ErrUnknownKey = errors.New("not a filterable keyword")

// Clause is a set of key-value pairs that matches when any of its keys match.
type Clause map[string]string

// Filter selects items using include and exclude clauses. The zero value
// matches everything.
type Filter struct {
	// Include clauses must all match for an item to be kept.
	Include []Clause
	// Exclude clauses remove an item if any of them match.
	Exclude []Clause
}

// Include returns a Filter with a single include clause.
func Include(c Clause) Filter {
	return Filter{Include: []Clause{c}}
}

// Exclude returns a Filter with a single exclude clause.
func Exclude(c Clause) Filter {
	return Filter{Exclude: []Clause{c}}
}

// IsEmpty reports whether the filter has no key-value pairs, i.e. it matches
// everything.
func (f Filter) IsEmpty() bool {
	return !hasPairs(f.Include) && !hasPairs(f.Exclude)
}

// Clone returns a deep copy of the filter.
func (f Filter) Clone() Filter {
	return Filter{
		Include: cloneClauses(f.Include),
		Exclude: cloneClauses(f.Exclude),
	}
}

// And returns a filter that keeps only the items that both f and other keep.
func (f Filter) And(other Filter) Filter {
	return Filter{
		Include: append(cloneClauses(f.Include), cloneClauses(other.Include)...),
		Exclude: append(cloneClauses(f.Exclude), cloneClauses(other.Exclude)...),
	}
}

func hasPairs(clauses []Clause) bool {
	for _, c := range clauses {
		if len(c) > 0 {
			return true
		}
	}
	return false
}

func cloneClauses(clauses []Clause) []Clause {
	if clauses == nil {
		return nil
	}
	out := make([]Clause, 0, len(clauses))
	for _, c := range clauses {
		out = append(out, maps.Clone(c))
	}
	return out
}

// Term is a single key and its alternative values, with the values compiled
// as regular expressions.
type Term struct {
	Key      string
	Values   []string
	patterns []*regexp.Regexp
	folded   []*regexp.Regexp
}

func newTerm(key, value string) (Term, error) {
	t := Term{Key: key, Values: strings.Split(value, Delimiter)}
	for _, v := range t.Values {
		p, err := regexp.Compile(v)
		if err != nil {
			return Term{}, fmt.Errorf("invalid filter value for '%s': %w", key, err)
		}
		t.patterns = append(t.patterns, p)
		t.folded = append(t.folded, regexp.MustCompile("(?i)"+v))
	}
	return t, nil
}

// Match reports whether any of the term values matches s.
func (t Term) Match(s string) bool {
	for _, p := range t.patterns {
		if p.MatchString(s) {
			return true
		}
	}
	return false
}

// MatchAny reports whether any of the term values matches any of ss.
func (t Term) MatchAny(ss []string) bool {
	return slices.ContainsFunc(ss, t.Match)
}

// MatchAnyFold is like MatchAny, but case-insensitive.
func (t Term) MatchAnyFold(ss []string) bool {
	for _, p := range t.folded {
		if slices.ContainsFunc(ss, p.MatchString) {
			return true
		}
	}
	return false
}

// MatchBool reports whether any of the term values, parsed as booleans,
// equals b.
func (t Term) MatchBool(b bool) (bool, error) {
	for _, v := range t.Values {
		parsed, err := strconv.ParseBool(v)
		if err != nil {
			return false, fmt.Errorf("invalid filter value for '%s': %w", t.Key, err)
		}
		if parsed == b {
			return true, nil
		}
	}
	return false, nil
}

// Matcher reports whether item matches term. It returns ErrUnknownKey if it
// can not filter on term.Key.
type Matcher[T any] func(item T, term Term) (bool, error)

type compiledClause []Term

func compile(clauses []Clause) ([]compiledClause, error) {
	var out []compiledClause
	for _, c := range clauses {
		if len(c) == 0 {
			continue
		}
		compiled := make(compiledClause, 0, len(c))
		for _, key := range slices.Sorted(maps.Keys(c)) {
			t, err := newTerm(key, c[key])
			if err != nil {
				return nil, err
			}
			compiled = append(compiled, t)
		}
		out = append(out, compiled)
	}
	return out, nil
}

// Apply splits items into those kept by the filter and those removed by it.
// Both slices preserve the order of items.
func Apply[T any](items []T, f Filter, match Matcher[T]) (kept []T, removed []T, err error) {
	include, err := compile(f.Include)
	if err != nil {
		return nil, nil, err
	}
	exclude, err := compile(f.Exclude)
	if err != nil {
		return nil, nil, err
	}

	warned := map[string]bool{}
	matches := func(item T, c compiledClause) (bool, error) {
		for _, t := range c {
			ok, err := match(item, t)
			if errors.Is(err, ErrUnknownKey) {
				if !warned[t.Key] {
					warned[t.Key] = true
					log.Warnf("'%s' is not a filterable keyword. Ignoring", t.Key)
				}
				continue
			}
			if err != nil {
				return false, err
			}
			if ok {
				return true, nil
			}
		}
		return false, nil
	}

	for _, item := range items {
		keep := true
		for _, c := range include {
			ok, err := matches(item, c)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				keep = false
				break
			}
		}
		for _, c := range exclude {
			if !keep {
				break
			}
			ok, err := matches(item, c)
			if err != nil {
				return nil, nil, err
			}
			if ok {
				keep = false
			}
		}
		if keep {
			kept = append(kept, item)
		} else {
			removed = append(removed, item)
		}
	}
	return kept, removed, nil
}
