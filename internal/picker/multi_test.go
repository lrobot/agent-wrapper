package picker

import (
	"slices"
	"testing"
)

func TestCatalogSelection(t *testing.T) {
	models := []Model{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	for _, tc := range []struct {
		input   string
		want    []string
		invalid bool
	}{
		{"3,1,3", []string{"c", "a"}, false}, {"all", []string{"a", "b", "c"}, false},
		{"1,99", nil, true}, {"0", nil, true}, {"unknown", nil, true},
	} {
		got, err := parseSelection(tc.input, models)
		if !slices.Equal(got, tc.want) || (err != nil) != tc.invalid {
			t.Errorf("%q: got %v, %v", tc.input, got, err)
		}
	}
}
