package waiver

import (
	"slices"
	"testing"
)

func TestTooLong(t *testing.T) {
	file := File{Waivers: []Waiver{
		{ID: "expired", Expires: "2026-01-01"},
		{ID: "month", Expires: "2027-01-14"},
		{ID: "a-day-more", Expires: "2027-01-15"},
		{ID: "years", Expires: "2035-01-01"},
	}}
	for days, want := range map[int][]string{
		-1:   {},
		0:    {},
		30:   {"a-day-more", "years"},
		31:   {"years"},
		9999: {},
	} {
		if got := ids(file.TooLong(today, days)); !slices.Equal(got, want) {
			t.Errorf("max %d days: %v, want %v", days, got, want)
		}
	}
}
