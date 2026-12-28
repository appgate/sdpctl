package filter

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

type item struct {
	name string
	site string
	tags []string
	on   bool
}

func matchItem(i item, t Term) (bool, error) {
	switch t.Key {
	case "name":
		return t.Match(i.name), nil
	case "site":
		return t.Match(i.site), nil
	case "tag":
		return t.MatchAnyFold(i.tags), nil
	case "on":
		return t.MatchBool(i.on)
	default:
		return false, ErrUnknownKey
	}
}

func names(items []item) []string {
	var out []string
	for _, i := range items {
		out = append(out, i.name)
	}
	return out
}

func TestApply(t *testing.T) {
	items := []item{
		{name: "gw-a1", site: "a", tags: []string{"edge"}, on: true},
		{name: "gw-a2", site: "a", tags: []string{"Canary"}, on: true},
		{name: "gw-b1", site: "b", tags: []string{"edge"}, on: false},
		{name: "ctrl-a", site: "a", on: true},
	}
	tests := []struct {
		name        string
		filter      Filter
		wantKept    []string
		wantRemoved []string
		wantErr     string
	}{
		{
			name:     "zero value keeps everything",
			wantKept: []string{"gw-a1", "gw-a2", "gw-b1", "ctrl-a"},
		},
		{
			name:     "empty clauses are ignored",
			filter:   Filter{Include: []Clause{{}}, Exclude: []Clause{{}}},
			wantKept: []string{"gw-a1", "gw-a2", "gw-b1", "ctrl-a"},
		},
		{
			name:        "keys within a clause are OR'd",
			filter:      Include(Clause{"name": "^ctrl", "site": "b"}),
			wantKept:    []string{"gw-b1", "ctrl-a"},
			wantRemoved: []string{"gw-a1", "gw-a2"},
		},
		{
			name:        "values within a key are OR'd",
			filter:      Include(Clause{"name": "a1" + Delimiter + "b1"}),
			wantKept:    []string{"gw-a1", "gw-b1"},
			wantRemoved: []string{"gw-a2", "ctrl-a"},
		},
		{
			name:        "include clauses are AND'd",
			filter:      Filter{Include: []Clause{{"name": "^gw"}, {"site": "a"}}},
			wantKept:    []string{"gw-a1", "gw-a2"},
			wantRemoved: []string{"gw-b1", "ctrl-a"},
		},
		{
			name:        "exclude clauses are OR'd",
			filter:      Filter{Exclude: []Clause{{"tag": "canary"}, {"on": "false"}}},
			wantKept:    []string{"gw-a1", "ctrl-a"},
			wantRemoved: []string{"gw-a2", "gw-b1"},
		},
		{
			name: "include and exclude combined",
			filter: Filter{
				Include: []Clause{{"name": "^gw"}, {"site": "a"}},
				Exclude: []Clause{{"tag": "canary"}},
			},
			wantKept:    []string{"gw-a1"},
			wantRemoved: []string{"gw-a2", "gw-b1", "ctrl-a"},
		},
		{
			name:        "unknown key never matches an include clause",
			filter:      Include(Clause{"bogus": "x"}),
			wantRemoved: []string{"gw-a1", "gw-a2", "gw-b1", "ctrl-a"},
		},
		{
			name:     "unknown key never matches an exclude clause",
			filter:   Exclude(Clause{"bogus": "x"}),
			wantKept: []string{"gw-a1", "gw-a2", "gw-b1", "ctrl-a"},
		},
		{
			name:    "invalid regex",
			filter:  Filter{Include: []Clause{{"name": "gw"}, {"site": "*"}}},
			wantErr: "invalid filter value for 'site'",
		},
		{
			name:    "invalid bool",
			filter:  Include(Clause{"on": "maybe"}),
			wantErr: "invalid filter value for 'on'",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			kept, removed, err := Apply(items, tt.filter, matchItem)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Apply() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Apply() unexpected error: %v", err)
			}
			if diff := cmp.Diff(tt.wantKept, names(kept)); diff != "" {
				t.Errorf("kept (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tt.wantRemoved, names(removed)); diff != "" {
				t.Errorf("removed (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFilterAnd(t *testing.T) {
	a := Exclude(Clause{"active": "false"})
	b := Filter{Include: []Clause{{"name": "x"}}, Exclude: []Clause{{"tag": "y"}}}
	got := a.And(b)
	want := Filter{
		Include: []Clause{{"name": "x"}},
		Exclude: []Clause{{"active": "false"}, {"tag": "y"}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("And() (-want +got):\n%s", diff)
	}
	got.Exclude[0]["active"] = "true"
	if a.Exclude[0]["active"] != "false" {
		t.Error("And() must not share clauses with its operands")
	}
}

func TestFilterIsEmpty(t *testing.T) {
	if !(Filter{}).IsEmpty() {
		t.Error("zero value should be empty")
	}
	if !(Filter{Include: []Clause{{}}, Exclude: []Clause{nil}}).IsEmpty() {
		t.Error("filter with only empty clauses should be empty")
	}
	if (Exclude(Clause{"name": "x"})).IsEmpty() {
		t.Error("filter with a pair should not be empty")
	}
}
