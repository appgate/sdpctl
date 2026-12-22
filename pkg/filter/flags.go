package filter

import (
	"encoding/csv"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/pflag"

	log "github.com/sirupsen/logrus"
)

const (
	IncludeFlag = "include"
	ExcludeFlag = "exclude"
)

// AddFlags registers the stackable '--include' and '--exclude' flags on fs.
func AddFlags(fs *pflag.FlagSet, includeUsage, excludeUsage string) {
	fs.VarP(&clauseValue{}, IncludeFlag, "i", includeUsage)
	fs.VarP(&clauseValue{}, ExcludeFlag, "e", excludeUsage)
}

// FromFlags returns the filter given on the command line. Every occurrence of
// '--include' or '--exclude' adds one clause. Flags that are not defined on fs
// are treated as not given.
func FromFlags(fs *pflag.FlagSet) (Filter, error) {
	var f Filter
	for _, x := range []struct {
		name string
		dst  *[]Clause
	}{
		{IncludeFlag, &f.Include},
		{ExcludeFlag, &f.Exclude},
	} {
		fl := fs.Lookup(x.name)
		if fl == nil {
			continue
		}
		v, ok := fl.Value.(*clauseValue)
		if !ok {
			return Filter{}, fmt.Errorf("flag '%s' is not a filter flag", x.name)
		}
		*x.dst = cloneClauses(v.clauses)
	}
	return f, nil
}

// Parse reads the '--include', '--exclude', '--order-by' and '--descending'
// flags and combines them with the command default filter.
//
// A key given in any '--include' ('--exclude') clause replaces that key in
// the default include (exclude) clauses, so users can override a default such
// as 'exclude active=false'. The defaults are not modified.
func Parse(fs *pflag.FlagSet, defaults Filter) (Filter, []string, bool) {
	user, err := FromFlags(fs)
	if err != nil {
		log.WithError(err).Error("failed to parse filter")
	}

	base := Filter{
		Include: withoutKeys(defaults.Include, user.Include),
		Exclude: withoutKeys(defaults.Exclude, user.Exclude),
	}

	orderBy, _ := fs.GetStringSlice("order-by")
	descending, _ := fs.GetBool("descending")

	return base.And(user), orderBy, descending
}

// withoutKeys returns a copy of clauses with every key used in overrides
// removed. Clauses left empty are dropped.
func withoutKeys(clauses, overrides []Clause) []Clause {
	var out []Clause
	for _, c := range clauses {
		c = maps.Clone(c)
		for _, o := range overrides {
			for k := range o {
				delete(c, k)
			}
		}
		if len(c) > 0 {
			out = append(out, c)
		}
	}
	return out
}

// clauseValue is a pflag.Value that appends one Clause per occurrence of the
// flag. Each occurrence uses the same 'key=value,key=value' syntax as
// pflag's StringToString flags.
type clauseValue struct {
	clauses []Clause
}

func (v *clauseValue) Set(val string) error {
	var pairs []string
	switch strings.Count(val, "=") {
	case 0:
		return fmt.Errorf("%s must be formatted as key=value", val)
	case 1:
		pairs = []string{strings.Trim(val, `"`)}
	default:
		var err error
		if pairs, err = csv.NewReader(strings.NewReader(val)).Read(); err != nil {
			return err
		}
	}

	clause := make(Clause, len(pairs))
	for _, pair := range pairs {
		k, value, ok := strings.Cut(pair, "=")
		if !ok {
			return fmt.Errorf("%s must be formatted as key=value", pair)
		}
		clause[k] = value
	}

	v.clauses = append(v.clauses, clause)
	return nil
}

func (v *clauseValue) Type() string {
	return "key=value"
}

func (v *clauseValue) String() string {
	parts := make([]string, 0, len(v.clauses))
	for _, c := range v.clauses {
		pairs := make([]string, 0, len(c))
		for _, k := range slices.Sorted(maps.Keys(c)) {
			pairs = append(pairs, k+"="+c[k])
		}
		parts = append(parts, "["+strings.Join(pairs, ",")+"]")
	}
	return strings.Join(parts, " ")
}
