package filter

import (
	"github.com/spf13/pflag"

	log "github.com/sirupsen/logrus"
)

// Parse reads the '--include', '--exclude', '--order-by' and '--descending'
// flags and combines them with the command default filter. The defaults are
// not modified.
func Parse(flags *pflag.FlagSet, defaults Filter) (Filter, []string, bool) {
	result := defaults.Clone()

	for _, f := range []struct {
		name string
		dst  *[]Clause
	}{
		{"include", &result.Include},
		{"exclude", &result.Exclude},
	} {
		arg, err := flags.GetStringToString(f.name)
		if err != nil {
			log.WithError(err).Error("failed to parse filter")
			continue
		}
		if len(arg) == 0 {
			continue
		}
		if len(*f.dst) == 0 {
			*f.dst = []Clause{{}}
		}
		for k, v := range arg {
			(*f.dst)[0][k] = v
		}
	}

	orderBy, _ := flags.GetStringSlice("order-by")
	descending, _ := flags.GetBool("descending")

	return result, orderBy, descending
}
