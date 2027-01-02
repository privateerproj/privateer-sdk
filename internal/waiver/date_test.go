package waiver

import (
	"strings"
	"testing"
	"time"
)

func at(value string) time.Time {
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		panic(err)
	}
	return t
}

// A waiver holds through the whole of its last day, in UTC.
func TestExpired(t *testing.T) {
	w := Waiver{Expires: "2027-01-31"}
	for moment, want := range map[string]bool{
		"2027-01-01T00:00:00Z":      false,
		"2027-01-31T00:00:00Z":      false,
		"2027-01-31T23:59:59Z":      false,
		"2027-02-01T00:00:00Z":      true,
		"2027-02-01T00:30:00+02:00": false,
		"2027-01-31T23:30:00-02:00": true,
	} {
		if got := w.Expired(at(moment)); got != want {
			t.Errorf("at %s: Expired = %t, want %t", moment, got, want)
		}
	}
}

// Anything that cannot be read as a date accepts nothing.
func TestExpired_UnreadableDate(t *testing.T) {
	for _, value := range []string{"", "soon", "31/01/2027", "2027-02-30", "2027-1-5"} {
		if !(Waiver{Expires: value}).Expired(at("2000-01-01T00:00:00Z")) {
			t.Errorf("expires %q must count as expired", value)
		}
	}
}

func TestValidate_Dates(t *testing.T) {
	for name, change := range map[string]func(*Waiver){
		"expires": func(w *Waiver) { w.Expires = "next week" },
		"created": func(w *Waiver) { w.Created = "yesterday" },
	} {
		w := valid()
		change(&w)
		if err := w.Validate(); err == nil || !strings.Contains(err.Error(), name+" \"") {
			t.Errorf("err = %v, want it to name %s", err, name)
		}
	}
}

func TestExpiresAfter(t *testing.T) {
	for days, want := range map[int]string{0: "2026-12-15", 1: "2026-12-16", 30: "2027-01-14"} {
		if got := ExpiresAfter(at("2026-12-15T23:00:00Z"), days); got != want {
			t.Errorf("ExpiresAfter(%d) = %s, want %s", days, got, want)
		}
	}
}
