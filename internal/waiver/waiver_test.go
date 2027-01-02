package waiver

import (
	"strings"
	"testing"
)

// valid returns a waiver that passes validation, for a test to change.
func valid() Waiver {
	return Waiver{ID: "W-1", Target: "repo", Control: "C1", Reason: "tracked", Expires: "2027-01-31"}
}

func TestValidate_RequiredFields(t *testing.T) {
	if err := valid().Validate(); err != nil {
		t.Fatalf("a complete waiver is invalid: %v", err)
	}
	for field, clear := range map[string]func(*Waiver){
		"id":      func(w *Waiver) { w.ID = "" },
		"target":  func(w *Waiver) { w.Target = " " },
		"control": func(w *Waiver) { w.Control = "" },
		"reason":  func(w *Waiver) { w.Reason = "\t" },
		"expires": func(w *Waiver) { w.Expires = "" },
	} {
		w := valid()
		clear(&w)
		if err := w.Validate(); err == nil || !strings.Contains(err.Error(), field+" is required") {
			t.Errorf("without %s: err = %v", field, err)
		}
	}
}

// Every problem is reported at once, so a file is fixed in one pass.
func TestValidate_ReportsEveryProblem(t *testing.T) {
	err := Waiver{}.Validate()
	for _, field := range []string{"id", "target", "control", "reason", "expires"} {
		if err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("err = %v, want it to name %s", err, field)
		}
	}
}

func TestAppliesTo(t *testing.T) {
	for name, tc := range map[string]struct {
		change                   func(*Waiver)
		target, catalog, control string
		want                     bool
	}{
		"the same":                {target: "repo", catalog: "a", control: "C1", want: true},
		"target in another case":  {target: "Repo", catalog: "a", control: "C1", want: true},
		"another target":          {target: "other", catalog: "a", control: "C1"},
		"another control":         {target: "repo", catalog: "a", control: "C2"},
		"control in another case": {target: "repo", catalog: "a", control: "c1"},
		"any target":              {change: func(w *Waiver) { w.Target = AnyTarget }, target: "other", catalog: "a", control: "C1", want: true},
		"the named catalog":       {change: func(w *Waiver) { w.Catalog = "a" }, target: "repo", catalog: "a", control: "C1", want: true},
		"another catalog":         {change: func(w *Waiver) { w.Catalog = "a" }, target: "repo", catalog: "b", control: "C1"},
	} {
		w := valid()
		if tc.change != nil {
			tc.change(&w)
		}
		if got := w.AppliesTo(tc.target, tc.catalog, tc.control); got != tc.want {
			t.Errorf("%s: AppliesTo = %t, want %t", name, got, tc.want)
		}
	}
}
