package pluginkit

import (
	"fmt"
	"strings"
	"testing"
)

// aliasLadder builds levels of anchors where each level repeats the previous
// one width times, so the document expands to width^levels nodes while its
// source stays a few hundred bytes.
func aliasLadder(levels, width int) string {
	var b strings.Builder
	b.WriteString("l0: &l0 [" + strings.TrimSuffix(strings.Repeat("x, ", width), ", ") + "]\n")
	for i := 1; i < levels; i++ {
		ref := fmt.Sprintf("*l%d, ", i-1)
		fmt.Fprintf(&b, "l%d: &l%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(ref, width), ", "))
	}
	return b.String()
}

func TestParseCatalogRefusesMalformedAliases(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name:    "alias inside its own anchor",
			yaml:    "a: &a [*a]\n",
			wantErr: "alias *a at line 1 refers to the anchor that contains it",
		},
		{
			name:    "alias nested deep inside its own anchor",
			yaml:    "metadata: &m\n  id: x\n  extra:\n    - y\n    - *m\n",
			wantErr: "alias *m at line 5 refers to the anchor that contains it",
		},
		{
			name:    "aliases that expand past the bound",
			yaml:    aliasLadder(9, 9),
			wantErr: "aliases expand to more than",
		},
		{
			name:    "binary tag where the decoder expects a sequence",
			yaml:    "controls: !!binary aGVsbG8=\n",
			wantErr: "malformed catalog YAML",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			catalog, err := ParseCatalog([]byte(tc.yaml))
			if err == nil {
				t.Fatalf("ParseCatalog accepted %q", tc.yaml)
			}
			if catalog != nil {
				t.Errorf("ParseCatalog returned a catalog with error %v", err)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not mention %q", err, tc.wantErr)
			}
		})
	}
}

func TestParseCatalogAcceptsOrdinaryAliases(t *testing.T) {
	cases := map[string]string{
		"scalar alias":           "metadata: {id: &id cat-1, description: *id}\n",
		"alias after its anchor": "x: &shared [a, b]\ny: *shared\nz: *shared\n",
		"expansion under bound":  aliasLadder(4, 9),
		"anchor name redefined":  "x: &a [1]\ny: *a\nz: &a [2]\nw: *a\n",
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseCatalog([]byte(doc)); err != nil && strings.Contains(err.Error(), "malformed catalog YAML") {
				t.Fatalf("ParseCatalog refused an acceptable alias: %v", err)
			}
		})
	}
}
