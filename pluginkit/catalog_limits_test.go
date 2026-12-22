package pluginkit

import (
	"strings"
	"testing"
)

// shrinkingKeyDoc nests n block mappings where each key is one byte shorter
// than its parent's, so every ':' lands in the same column and only where each
// key starts shows the depth.
func shrinkingKeyDoc(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(strings.Repeat(" ", i))
		b.WriteString(strings.Repeat("k", n-i))
		b.WriteString(":\n")
	}
	b.WriteString(strings.Repeat(" ", n) + "v\n")
	return b.String()
}

// shrinkingFlowKeyDoc is shrinkingKeyDoc with flow sequences as keys: each
// closing bracket, where the ':' follows, lands in the same column.
func shrinkingFlowKeyDoc(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(strings.Repeat(" ", i))
		b.WriteString("[" + strings.Repeat("k", n-i) + "]:\n")
	}
	b.WriteString(strings.Repeat(" ", n) + "v\n")
	return b.String()
}

// alternatingDoc nests a mapping and a sequence per line: "a:" then an
// indentless "- k:", whose mapping holds the next indentless sequence.
func alternatingDoc(n int) string {
	var b strings.Builder
	b.WriteString("a:\n")
	for i := 1; i <= n; i++ {
		b.WriteString(strings.Repeat(" ", 2*(i-1)))
		b.WriteString("- k:\n")
	}
	b.WriteString(strings.Repeat(" ", 2*n) + "v\n")
	return b.String()
}

// A document that nests collections deeper than maxNesting is refused from the
// token stream, before the parser can allocate memory quadratically in depth.
func TestParseCatalogRefusesDeepNesting(t *testing.T) {
	n := maxNesting + 1
	for _, tt := range []struct{ name, doc string }{
		{name: "flow sequence", doc: strings.Repeat("[", n) + strings.Repeat("]", n)},
		{name: "flow mapping", doc: strings.Repeat("{a: ", n) + "1" + strings.Repeat("}", n)},
		{name: "block sequence", doc: strings.Repeat("- ", n) + "1"},
		// Each ':' is in the same column as its parent's; only the key
		// starts move right.
		{name: "shrinking block keys", doc: shrinkingKeyDoc(n)},
		// The same, with the key start hidden behind a flow collection.
		{name: "shrinking flow keys", doc: shrinkingFlowKeyDoc(n)},
		// Every line nests a sequence and a mapping, so counting one of
		// the two per line would see half the depth.
		{name: "alternating sequence and mapping", doc: alternatingDoc(n / 2)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseCatalog([]byte(tt.doc))
			if err == nil || !strings.Contains(err.Error(), "nesting deeper than") {
				t.Fatalf("ParseCatalog() error = %v, want a nesting limit error", err)
			}
		})
	}
}

// The nesting limit must not refuse a document one level under it.
func TestCheckLimitsAcceptsDepthAtLimit(t *testing.T) {
	n := maxNesting - 1
	doc := strings.Repeat("[", n) + "1" + strings.Repeat("]", n)
	if err := checkLimits([]byte(doc)); err != nil {
		t.Fatalf("checkLimits() at the limit = %v, want no error", err)
	}
}

// A depth limit alone does not bound the parser: a shallow document can still
// hold millions of nodes. The byte and token limits bound that.
func TestParseCatalogRefusesOversizedDocument(t *testing.T) {
	_, err := ParseCatalog([]byte(strings.Repeat("a", maxCatalogBytes+1)))
	if err == nil || !strings.Contains(err.Error(), "byte limit") {
		t.Fatalf("ParseCatalog() error = %v, want a byte limit error", err)
	}
}

func TestParseCatalogRefusesTooManyTokens(t *testing.T) {
	// Two tokens per byte of "0,", so the document stays well under the byte
	// limit while passing the token limit.
	doc := "[" + strings.Repeat("0,", maxCatalogTokens/2) + "]"
	if len(doc) > maxCatalogBytes {
		t.Fatalf("test document is %d bytes, over the byte limit it must stay under", len(doc))
	}
	_, err := ParseCatalog([]byte(doc))
	if err == nil || !strings.Contains(err.Error(), "tokens") {
		t.Fatalf("ParseCatalog() error = %v, want a token limit error", err)
	}
}
