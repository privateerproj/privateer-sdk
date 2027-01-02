package waiver

// today is the fixed "now" the tests apply waivers on.
var today = at("2026-12-15T12:00:00Z")

// ids lists the ids of waivers, in order.
func ids(waivers []Waiver) []string {
	out := []string{}
	for _, w := range waivers {
		out = append(out, w.ID)
	}
	return out
}
