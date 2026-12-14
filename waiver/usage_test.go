package waiver

import (
	"slices"
	"testing"
	"time"
)

func TestApply_UnusedAndExpiring(t *testing.T) {
	soon := waiving("soon", "C1")
	soon.Expires = "2026-12-20"
	later := waiving("later", "C2")
	idle := waiving("idle", "C3")
	otherTarget := waiving("elsewhere", "C3")
	otherTarget.Target = "not-run"
	otherCatalog := waiving("other-catalog", "C3")
	otherCatalog.Catalog = "cis"
	gone := waiving("gone", "C3")
	gone.Expires = "2026-01-01"
	file := File{Waivers: []Waiver{soon, later, idle, otherTarget, otherCatalog, gone}}
	r := report(control("C1", "Failed"), control("C2", "Failed"), control("C3", "Passed"))

	for name, tc := range map[string]struct {
		warn     time.Duration
		expiring []string
	}{
		"no warning":  {warn: 0},
		"a week":      {warn: 7 * 24 * time.Hour, expiring: []string{"soon"}},
		"a long time": {warn: 100 * 24 * time.Hour, expiring: []string{"soon", "later"}},
	} {
		got, err := Apply(r, file, Options{Now: today, WarnWithin: tc.warn})
		if err != nil {
			t.Fatal(err)
		}
		if expiring := ids(got.Expiring); !slices.Equal(expiring, append([]string{}, tc.expiring...)) {
			t.Errorf("%s: expiring = %v, want %v", name, expiring, tc.expiring)
		}
		if unused := ids(got.Unused); !slices.Equal(unused, []string{"idle"}) {
			t.Errorf("%s: unused = %v, want idle", name, unused)
		}
	}
}
