package filter

import (
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func newFlagSet(t *testing.T, args ...string) *pflag.FlagSet {
	t.Helper()
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	AddFlags(fs, "include", "exclude")
	fs.StringSlice("order-by", []string{"name"}, "")
	fs.Bool("descending", false, "")
	if err := fs.Parse(args); err != nil {
		t.Fatalf("Parse(%v) error: %v", args, err)
	}
	return fs
}

func TestFromFlags(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want Filter
	}{
		{
			name: "no flags",
		},
		{
			name: "single flag with several keys is one clause",
			args: []string{"--include", "function=gateway,site=a"},
			want: Include(Clause{"function": "gateway", "site": "a"}),
		},
		{
			name: "single pair keeps commas in the value",
			args: []string{"-i", "name=a,b"},
			want: Include(Clause{"name": "a,b"}),
		},
		{
			name: "repeated flags stack as separate clauses",
			args: []string{"-i", "function=gateway", "-i", "site=a&b", "-e", "tag=canary", "--exclude=active=false"},
			want: Filter{
				Include: []Clause{{"function": "gateway"}, {"site": "a&b"}},
				Exclude: []Clause{{"tag": "canary"}, {"active": "false"}},
			},
		},
		{
			name: "repeating the same key keeps both clauses",
			args: []string{"-i", "name=a", "-i", "name=b"},
			want: Filter{Include: []Clause{{"name": "a"}, {"name": "b"}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FromFlags(newFlagSet(t, tt.args...))
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("FromFlags() (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFlagRejectsMissingValue(t *testing.T) {
	fs := pflag.NewFlagSet("test", pflag.ContinueOnError)
	AddFlags(fs, "", "")
	if err := fs.Parse([]string{"-i", "name"}); err == nil {
		t.Error("expected an error for a value without '='")
	}
}

func TestFromFlagsUndefined(t *testing.T) {
	got, err := FromFlags(pflag.NewFlagSet("test", pflag.ContinueOnError))
	if err != nil || !got.IsEmpty() {
		t.Errorf("FromFlags() = %v, %v; want empty filter and no error", got, err)
	}
}

func TestParse(t *testing.T) {
	defaults := Exclude(Clause{"active": "false"})
	tests := []struct {
		name string
		args []string
		want Filter
	}{
		{
			name: "defaults only",
			want: Exclude(Clause{"active": "false"}),
		},
		{
			name: "user clauses are added to defaults",
			args: []string{"-i", "function=gateway", "-i", "site=a", "-e", "tag=canary"},
			want: Filter{
				Include: []Clause{{"function": "gateway"}, {"site": "a"}},
				Exclude: []Clause{{"active": "false"}, {"tag": "canary"}},
			},
		},
		{
			name: "user key overrides the same default key",
			args: []string{"-e", "name=x", "-e", "active=true"},
			want: Filter{Exclude: []Clause{{"name": "x"}, {"active": "true"}}},
		},
		{
			name: "include keys do not override exclude defaults",
			args: []string{"-i", "active=false"},
			want: Filter{
				Include: []Clause{{"active": "false"}},
				Exclude: []Clause{{"active": "false"}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, orderBy, descending := Parse(newFlagSet(t, tt.args...), defaults)
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("Parse() (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff([]string{"name"}, orderBy); diff != "" || descending {
				t.Errorf("Parse() orderBy = %v, descending = %v", orderBy, descending)
			}
		})
	}
	if diff := cmp.Diff(Exclude(Clause{"active": "false"}), defaults); diff != "" {
		t.Errorf("Parse() modified the defaults:\n%s", diff)
	}
}

// The appliance command defines the filter flags as persistent flags with
// TraverseChildren, so they may be given before or after the subcommand.
func TestFlagsWithTraverseChildren(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want Filter
	}{
		{
			name: "flags after subcommand",
			args: []string{"child", "-i", "name=a", "-i", "site=b"},
			want: Filter{Include: []Clause{{"name": "a"}, {"site": "b"}}},
		},
		{
			name: "flags before and after subcommand",
			args: []string{"-i", "name=a", "child", "-i", "site=b", "-e", "tag=x"},
			want: Filter{
				Include: []Clause{{"name": "a"}, {"site": "b"}},
				Exclude: []Clause{{"tag": "x"}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got Filter
			parent := &cobra.Command{Use: "parent", TraverseChildren: true}
			AddFlags(parent.PersistentFlags(), "", "")
			child := &cobra.Command{
				Use: "child",
				RunE: func(cmd *cobra.Command, _ []string) error {
					var err error
					got, err = FromFlags(cmd.Flags())
					return err
				},
			}
			parent.AddCommand(child)
			parent.SetArgs(tt.args)
			if err := parent.Execute(); err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("FromFlags() (-want +got):\n%s", diff)
			}
		})
	}
}
