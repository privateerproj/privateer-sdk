package waiver

import "time"

// TooLong returns the live waivers that end more than maxDays days from now, so
// that a limit on how long a risk may be accepted can be enforced. A maxDays
// of zero or less is no limit.
func (f File) TooLong(now time.Time, maxDays int) []Waiver {
	if maxDays <= 0 {
		return nil
	}
	// Dates in DateLayout sort as text.
	limit := ExpiresAfter(now, maxDays)
	var out []Waiver
	for _, w := range f.Waivers {
		if !w.Expired(now) && w.Expires > limit {
			out = append(out, w)
		}
	}
	return out
}
