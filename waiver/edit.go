package waiver

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// NextID returns the first unused ID of the form W-<n>.
func (f File) NextID() string {
	for n := len(f.Waivers) + 1; ; n++ {
		id := fmt.Sprintf("W-%d", n)
		if !f.has(id) {
			return id
		}
	}
}

func (f File) has(id string) bool {
	return slices.ContainsFunc(f.Waivers, func(w Waiver) bool { return w.ID == id })
}

// Add appends a waiver and returns it as added: with the next free ID when it
// has none, and created today. It refuses an invalid or already expired
// waiver, a used ID, and a second live waiver for the same thing, which would
// make it unclear which date applies.
func (f *File) Add(w Waiver, now time.Time) (Waiver, error) {
	if w.ID == "" {
		w.ID = f.NextID()
	}
	w.Created = now.UTC().Format(DateLayout)
	if err := w.Validate(); err != nil {
		return w, fmt.Errorf("invalid waiver: %w", err)
	}
	if w.Expired(now) {
		return w, fmt.Errorf("invalid waiver: expires %s is in the past", w.Expires)
	}
	if f.has(w.ID) {
		return w, fmt.Errorf("id %q is already used", w.ID)
	}
	for _, other := range f.Waivers {
		if !other.Expired(now) && other.sameScope(w) {
			return w, fmt.Errorf("waiver %s already covers this until %s; remove it first", other.ID, other.Expires)
		}
	}
	f.Waivers = append(f.Waivers, w)
	return w, nil
}

// Remove drops the waivers with these IDs. It removes nothing unless every ID
// exists, so a typo cannot leave the file half changed.
func (f *File) Remove(ids ...string) error {
	var unknown []string
	for _, id := range ids {
		if !f.has(id) {
			unknown = append(unknown, fmt.Sprintf("%q", id))
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("no waiver %s", strings.Join(unknown, ", "))
	}
	f.Waivers = slices.DeleteFunc(f.Waivers, func(w Waiver) bool { return slices.Contains(ids, w.ID) })
	return nil
}

// Prune drops the expired waivers and returns them.
func (f *File) Prune(now time.Time) []Waiver {
	var pruned []Waiver
	kept := []Waiver{}
	for _, w := range f.Waivers {
		if w.Expired(now) {
			pruned = append(pruned, w)
		} else {
			kept = append(kept, w)
		}
	}
	f.Waivers = kept
	return pruned
}
