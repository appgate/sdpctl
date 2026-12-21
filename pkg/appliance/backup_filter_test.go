package appliance

import (
	"testing"

	"github.com/appgate/sdp-api-client-go/api/v25/openapi"
	"github.com/appgate/sdpctl/pkg/filter"
	"github.com/google/go-cmp/cmp"
)

func TestAddIncludeValues(t *testing.T) {
	appliances := []openapi.Appliance{
		{Name: "ctrl-a", Id: openapi.PtrString("1"), Site: openapi.PtrString("a"), Tags: []string{"primary"}, Controller: &openapi.ApplianceAllOfController{Enabled: openapi.PtrBool(true)}},
		{Name: "ctrl-b", Id: openapi.PtrString("2"), Site: openapi.PtrString("b"), Controller: &openapi.ApplianceAllOfController{Enabled: openapi.PtrBool(true)}},
		{Name: "portal-a", Id: openapi.PtrString("3"), Site: openapi.PtrString("a"), Portal: &openapi.Portal{Enabled: openapi.PtrBool(true)}},
		{Name: "portal-b", Id: openapi.PtrString("4"), Site: openapi.PtrString("b"), Portal: &openapi.Portal{Enabled: openapi.PtrBool(true)}},
	}
	tests := []struct {
		name   string
		filter filter.Filter
		key    string
		values []string
		want   []string
	}{
		{
			name:   "no filter selects only the added values",
			key:    "id",
			values: []string{"^1$"},
			want:   []string{"ctrl-a"},
		},
		{
			name:   "added values widen stacked include clauses",
			filter: filter.Filter{Include: []filter.Clause{{"function": "portal"}, {"site": "b"}}},
			key:    "id",
			values: []string{"^1$"},
			want:   []string{"ctrl-a", "portal-b"},
		},
		{
			name: "exclude clauses still apply to added values",
			filter: filter.Filter{
				Include: []filter.Clause{{"function": "portal"}, {"site": "b"}},
				Exclude: []filter.Clause{{"tag": "primary"}},
			},
			key:    "id",
			values: []string{"^1$"},
			want:   []string{"portal-b"},
		},
		{
			name:   "values are appended to an existing key",
			filter: filter.Include(filter.Clause{"name": "portal-a"}),
			key:    "name",
			values: []string{"ctrl-b"},
			want:   []string{"ctrl-b", "portal-a"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := tt.filter.Clone()
			addIncludeValues(&f, tt.key, tt.values...)
			got, _, err := FilterAppliances(appliances, f, []string{"name"}, false)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, a := range got {
				names = append(names, a.GetName())
			}
			if diff := cmp.Diff(tt.want, names); diff != "" {
				t.Errorf("selected (-want +got):\n%s", diff)
			}
		})
	}
}
