package config

import (
	"slices"
	"testing"
)

func TestAIVarKeys_ReturnsACopy(t *testing.T) {
	keys := AIVarKeys()
	if !slices.Contains(keys, "ai_provider") {
		t.Fatalf("AIVarKeys() = %v, want it to include ai_provider", keys)
	}

	keys[0] = "changed"

	if got := AIVarKeys(); slices.Contains(got, "changed") {
		t.Errorf("a caller's change reached the shared list: %v", got)
	}
}
