package waiver

import (
	"slices"
	"strings"
	"testing"
)

var today = at("2026-12-15T12:00:00Z")

func ids(waivers []Waiver) []string {
	out := []string{}
	for _, w := range waivers {
		out = append(out, w.ID)
	}
	return out
}

func TestAdd_AssignsIDAndDate(t *testing.T) {
	file := New()
	w := valid()
	w.ID = ""

	added, err := file.Add(w, today)

	if err != nil || added.ID != "W-1" || added.Created != "2026-12-15" {
		t.Fatalf("Add = %+v, %v", added, err)
	}
	if len(file.Waivers) != 1 || file.Waivers[0] != added {
		t.Errorf("waivers = %+v", file.Waivers)
	}
}

func TestNextID_SkipsUsedOnes(t *testing.T) {
	file := File{Waivers: []Waiver{{ID: "W-2"}, {ID: "W-3"}}}
	if got := file.NextID(); got != "W-4" {
		t.Errorf("NextID = %s, want W-4", got)
	}
}

func TestAdd_Refusals(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*Waiver)
		want   string
	}{
		"invalid":            {func(w *Waiver) { w.Reason = "" }, "reason is required"},
		"already expired":    {func(w *Waiver) { w.Expires = "2026-12-14" }, "is in the past"},
		"a used id":          {func(w *Waiver) { w.ID, w.Control = "W-1", "C9" }, "already used"},
		"the same scope":     {func(w *Waiver) {}, "already covers this"},
		"same, another case": {func(w *Waiver) { w.Target = "REPO" }, "already covers this"},
	} {
		t.Run(name, func(t *testing.T) {
			file := New()
			if _, err := file.Add(valid(), today); err != nil {
				t.Fatal(err)
			}
			w := valid()
			w.ID = ""
			tc.change(&w)

			_, err := file.Add(w, today)

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
			if len(file.Waivers) != 1 {
				t.Errorf("a refused waiver was added: %v", ids(file.Waivers))
			}
		})
	}
}

// A narrower or wider waiver, or one replacing an expired one, is allowed.
func TestAdd_DifferentScope(t *testing.T) {
	expired := valid()
	expired.ID, expired.Control, expired.Expires = "W-old", "C2", "2026-01-01"
	file := File{Waivers: []Waiver{valid(), expired}}
	for name, change := range map[string]func(*Waiver){
		"a requirement":    func(w *Waiver) { w.Requirement = "C1.1" },
		"one catalog":      func(w *Waiver) { w.Catalog = "a" },
		"every target":     func(w *Waiver) { w.Target = AnyTarget },
		"renewing expired": func(w *Waiver) { w.Control = "C2" },
	} {
		w := valid()
		w.ID = ""
		change(&w)
		if _, err := file.Add(w, today); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRemove(t *testing.T) {
	file := File{Waivers: []Waiver{{ID: "a"}, {ID: "b"}, {ID: "c"}}}

	if err := file.Remove("a", "nope"); err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Fatalf("err = %v, want it to name the unknown id", err)
	}
	if len(file.Waivers) != 3 {
		t.Fatalf("a failed removal changed the file: %v", ids(file.Waivers))
	}
	if err := file.Remove("a", "c"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if got := ids(file.Waivers); !slices.Equal(got, []string{"b"}) {
		t.Errorf("left %v, want b", got)
	}
}

func TestPrune(t *testing.T) {
	file := File{Waivers: []Waiver{
		{ID: "old", Expires: "2026-12-14"},
		{ID: "today", Expires: "2026-12-15"},
		{ID: "broken", Expires: "soon"},
		{ID: "later", Expires: "2027-06-01"},
	}}

	pruned := file.Prune(today)

	if got := ids(pruned); !slices.Equal(got, []string{"old", "broken"}) {
		t.Errorf("pruned %v", got)
	}
	if got := ids(file.Waivers); !slices.Equal(got, []string{"today", "later"}) {
		t.Errorf("left %v", got)
	}
}
