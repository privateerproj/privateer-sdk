package waiver

import (
	"fmt"
	"time"
)

// DateLayout is how Created and Expires are written.
const DateLayout = "2006-01-02"

// parseDate reads a YYYY-MM-DD date as the start of that day in UTC.
func parseDate(field, value string) (time.Time, error) {
	day, err := time.Parse(DateLayout, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("%s %q is not a date as YYYY-MM-DD", field, value)
	}
	return day, nil
}

// end is the first moment the waiver no longer applies: it holds through the
// whole of its expiry date.
func (w Waiver) end() (time.Time, error) {
	day, err := parseDate("expires", w.Expires)
	if err != nil {
		return time.Time{}, err
	}
	return day.AddDate(0, 0, 1), nil
}

// Expired reports whether the waiver no longer applies at now. A waiver with
// no readable expiry date is expired, so it can never accept anything.
func (w Waiver) Expired(now time.Time) bool {
	end, err := w.end()
	return err != nil || !now.Before(end)
}

// ExpiresAfter returns the expiry date of a waiver that runs days days from
// now.
func ExpiresAfter(now time.Time, days int) string {
	return now.UTC().AddDate(0, 0, days).Format(DateLayout)
}
