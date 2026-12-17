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

// redefinedLadder is a billion-laughs document that hides its size by
// redefining anchors: each level aliases a placeholder that is redefined
// later as the level before it, so counting anchors in document order sees
// small levels while a decoder that resolves each alias to the last anchor of
// that name expands width^levels nodes.
func redefinedLadder(levels, width int) string {
	var b strings.Builder
	for i := 1; i < levels; i++ {
		fmt.Fprintf(&b, "p%d: &p%d x\n", i, i)
	}
	fmt.Fprintf(&b, "l1: &l1 [%s]\n", strings.TrimSuffix(strings.Repeat("x, ", width), ", "))
	for i := 2; i <= levels; i++ {
		fmt.Fprintf(&b, "l%d: &l%d [%s]\n", i, i, strings.TrimSuffix(strings.Repeat(fmt.Sprintf("*p%d, ", i-1), width), ", "))
	}
	for i := 1; i < levels; i++ {
		fmt.Fprintf(&b, "r%d: &p%d [*l%d]\n", i, i, i)
	}
	return b.String()
}

// literalSeq returns a flow sequence body of n zero elements ("0,0,...").
func literalSeq(n int) string {
	return strings.TrimSuffix(strings.Repeat("0,", n), ",")
}

// A document that nests collections deeper than maxNesting is refused from the
// token stream, before the parser can allocate memory quadratically in depth.
// At this depth each shape below allocated hundreds of MB before the fix.
func TestParseCatalogRefusesDeepNesting(t *testing.T) {
	n := maxNesting + 1
	for _, tt := range []struct{ name, doc string }{
		{name: "flow sequence", doc: strings.Repeat("[", n) + strings.Repeat("]", n)},
		{name: "flow mapping", doc: strings.Repeat("{a: ", n) + "1" + strings.Repeat("}", n)},
		{name: "block sequence", doc: strings.Repeat("- ", n) + "1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseCatalog([]byte(tt.doc))
			if err == nil || !strings.Contains(err.Error(), "nesting deeper than") {
				t.Fatalf("ParseCatalog() error = %v, want a nesting limit error", err)
			}
		})
	}
}

// The limit must not refuse a document one level under it.
func TestCheckNestingAcceptsDepthAtLimit(t *testing.T) {
	n := maxNesting - 1
	doc := strings.Repeat("[", n) + "1" + strings.Repeat("]", n)
	if err := checkNesting([]byte(doc)); err != nil {
		t.Fatalf("checkNesting() at the limit = %v, want no error", err)
	}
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
			wantErr: `alias *"a" at line 1 refers to the anchor that contains it`,
		},
		{
			name:    "alias nested deep inside its own anchor",
			yaml:    "metadata: &m\n  id: x\n  extra:\n    - y\n    - *m\n",
			wantErr: `alias *"m" at line 5 refers to the anchor that contains it`,
		},
		{
			name:    "aliases that expand past the bound",
			yaml:    aliasLadder(9, 9),
			wantErr: "aliases expand to more than",
		},
		{
			name:    "aliases past the bound after >65536 literal nodes",
			yaml:    "pad: [" + literalSeq(maxAliasExpansion+1) + "]\n" + aliasLadder(9, 9),
			wantErr: "aliases expand to more than",
		},
		{
			name:    "aliases past the bound after >131073 literal nodes",
			yaml:    "pad: [" + literalSeq(2*maxAliasExpansion+2) + "]\n" + aliasLadder(9, 9),
			wantErr: "aliases expand to more than",
		},
		{
			name:    "single alias to anchor larger than bound",
			yaml:    "big: &big [" + literalSeq(maxAliasExpansion+1) + "]\ncopy: *big\n",
			wantErr: "aliases expand to more than",
		},
		{
			// goccy resolves *a to the last anchor named a, so a -> b -> a.
			name:    "cycle through a redefined anchor",
			yaml:    "x: &a [1]\ny: &b [*a]\nz: &a [*b]\n",
			wantErr: `anchor &"a" at line 3 is already defined at line 1`,
		},
		{
			name:    "anchor name redefined",
			yaml:    "x: &a [1]\ny: *a\nz: &a [2]\nw: *a\n",
			wantErr: `anchor &"a" at line 3 is already defined at line 1`,
		},
		{
			name:    "anchor name redefined with a different spelling",
			yaml:    "x: &a [1]\ny: &b [*a]\nz: &'a' [*b]\n",
			wantErr: `anchor &"a" at line 3 is already defined at line 1`,
		},
		{
			name:    "expansion hidden by redefined anchors",
			yaml:    redefinedLadder(8, 9),
			wantErr: "is already defined at line",
		},
		{
			name:    "alias before its anchor",
			yaml:    "x: &b [*a]\ny: &a [*b]\n",
			wantErr: `alias *"a" at line 1 refers to an anchor not defined before it`,
		},
		{
			name:    "escape byte in an anchor name",
			yaml:    "a: &a\x1bb [*a\x1bb]\n",
			wantErr: `alias *"a\x1bb" at line 1`,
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
			if strings.ContainsRune(err.Error(), 0x1b) {
				t.Errorf("error %q prints a raw escape byte", err)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not mention %q", err, tc.wantErr)
			}
		})
	}
}

func TestParseCatalogAcceptsOrdinaryAliases(t *testing.T) {
	cases := map[string]string{
		"scalar alias":                                "metadata: {id: &id cat-1, description: *id}\n",
		"alias after its anchor":                      "x: &shared [a, b]\ny: *shared\nz: *shared\n",
		"expansion under bound":                       aliasLadder(4, 9),
		"ordinary aliases after >65536 literal nodes": "pad: [" + literalSeq(maxAliasExpansion+1) + "]\n" + aliasLadder(4, 9),
		"unreferenced anchor larger than bound":       "big: &big [" + literalSeq(maxAliasExpansion+1) + "]\na: &a [x, y]\nb: *a\n",
		"merge key":                                   "base: &base {id: x}\nctl:\n  <<: *base\n  title: y\n",
	}
	for name, doc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseCatalog([]byte(doc)); err != nil && strings.Contains(err.Error(), "malformed catalog YAML") {
				t.Fatalf("ParseCatalog refused an acceptable alias: %v", err)
			}
		})
	}
}
