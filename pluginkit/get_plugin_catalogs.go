package pluginkit

import (
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"sync"

	"github.com/gemaraproj/go-gemara"
	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
)

// TODO: When loading the catalogs, queue them all up
// expect one catalog per file, and give each one its own gemara.ControlCatalog
// Then we just need some parent object that contains map of catalogs by Id
// and figure out where we need to pass that around

// getPluginCatalogs reads all YAML catalog files in the data directory and returns the complete catalog data.
// This is necessary when packaging the catalog files into a binary, which is not supported by the Gemara loader.
// If a catalog imports another, both should be in the same directory.
func getPluginCatalogs(dataDir string, files fs.FS) (catalogs []*gemara.ControlCatalog, err error) {
	// fs.FS paths use forward slashes on every OS, but plugins usually build
	// dataDir with filepath.Join, which gives data\catalogs on Windows.
	dataDir = filepath.ToSlash(dataDir)
	entries, err := fs.ReadDir(files, dataDir)
	// Only .yaml and .yml files are catalogs. A README or a subdirectory kept
	// next to them is skipped rather than parsed.
	var dir []fs.DirEntry
	for _, entry := range entries {
		if ext := path.Ext(entry.Name()); !entry.IsDir() && (ext == ".yaml" || ext == ".yml") {
			dir = append(dir, entry)
		}
	}
	// Check if files are in the right place
	if err != nil || len(dir) == 0 {
		return nil, fmt.Errorf("no contents found in directory: %s", dataDir)
	}

	catalogs = make([]*gemara.ControlCatalog, len(dir))
	errs := make([]error, len(dir))
	var wg sync.WaitGroup
	for i, file := range dir {
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			// This captures pre-RPC crash errors so they don't panic
			defer func() {
				if r := recover(); r != nil {
					errs[i] = fmt.Errorf("parsing catalog %q: %v", name, r)
				}
			}()
			catalogs[i], errs[i] = readYAMLFile(path.Join(dataDir, name), files)
		}(i, file.Name())
	}
	wg.Wait()

	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}

	return catalogs, nil
}

// readYAMLFile reads a single YAML file and returns the control family data.
func readYAMLFile(filePath string, files fs.FS) (*gemara.ControlCatalog, error) {
	data, err := fs.ReadFile(files, filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read file %s: %w", filePath, err)
	}
	catalog, err := ParseCatalog(data)
	if err != nil {
		return nil, fmt.Errorf("failed to unmarshal YAML %s: %w", filePath, err)
	}
	return catalog, nil
}

// ParseCatalog decodes one Gemara control catalog from YAML. It is the single
// decoder for catalogs the SDK reads, whether embedded in a plugin, read from
// the install cache, or pulled from grc.store at publish time.
//
// Catalog bytes can come from a registry, so ParseCatalog treats them as
// untrusted: a malformed document is returned as an error, never as a panic.
func ParseCatalog(data []byte) (catalog *gemara.ControlCatalog, err error) {
	// An alias cycle makes the decoder recurse until the goroutine stack
	// overflows, which is fatal and cannot be recovered, so it has to be
	// refused before decoding.
	if err := checkAliases(data); err != nil {
		return nil, err
	}
	defer func() {
		if r := recover(); r != nil {
			catalog, err = nil, fmt.Errorf("malformed catalog YAML: %v", r)
		}
	}()
	var c gemara.ControlCatalog
	// Use goccy/go-yaml (not gopkg.in/yaml.v3) so gemara enum types like EntityType
	// are unmarshaled via their UnmarshalYAML([]byte) methods.
	if err := yaml.Unmarshal(data, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// maxAliasExpansion bounds how many extra nodes aliases may add to a catalog
// when the decoder copies each aliased node into place. Real catalogs use few
// aliases, if any; the bound exists so a few hundred bytes of nested aliases
// (a "billion laughs" document) cannot make the decoder allocate gigabytes.
const maxAliasExpansion = 1 << 16

// maxCatalogBytes and maxCatalogTokens bound the work one catalog can make the
// lexer and parser do. The nesting limit alone only bounds the quadratic part:
// a shallow document with millions of nodes still allocates hundreds of MB
// (the lexer uses ~260 bytes per token, the AST about as much again). Real
// catalogs are far smaller: the OSPS baseline is ~80 KB and ~6.4k tokens, so
// both limits leave more than an order of magnitude of headroom. The token
// limit stays above the literal-node counts the alias bound already admits.
const (
	maxCatalogBytes  = 1 << 20 // 1 MiB
	maxCatalogTokens = 1 << 19 // 524288 tokens, ~270 MB of AST
)

// maxNesting bounds how deeply a catalog may nest YAML collections. The parser
// builds the AST recursively and allocates quadratically in depth (a 128 KB
// document of nested brackets allocates several GB), so without this a small
// catalog pulled from a registry could get the process OOM-killed, which no
// recover can catch. Real catalogs nest a handful of levels; this is far above
// that and far below a depth that hurts.
const maxNesting = 1000

// blockLevel is one open block collection on the path to the current token.
type blockLevel struct {
	col int
	seq bool // opened by a sequence entry rather than a mapping key
}

// checkLimits refuses a document that is too large, has too many tokens, or
// nests collections more than maxNesting deep. It reads the token stream,
// which is linear in the input, so the check itself costs nothing like the
// tree it prevents the parser from building. Block nesting is tracked by the
// column where each sequence or mapping entry starts, flow nesting by the open
// [ and {.
func checkLimits(data []byte) error {
	if len(data) > maxCatalogBytes {
		return fmt.Errorf("malformed catalog YAML: %d bytes is over the %d byte limit", len(data), maxCatalogBytes)
	}
	var block []blockLevel
	flowDepth := 0
	// entryCol is where the block entry being read starts: the first token
	// on its line, or the token after a "- ". A mapping entry is opened at
	// its key's start, not at the ':', because nested keys can be shorter
	// than their parent's and put every colon in the same column.
	entryCol := 1
	entryPending := false
	prevLine := 0
	for i, tok := range lexer.Tokenize(string(data)) {
		if i >= maxCatalogTokens {
			return fmt.Errorf("malformed catalog YAML: more than %d tokens", maxCatalogTokens)
		}
		line := 0
		if tok.Position != nil {
			line = tok.Position.Line
		}
		if flowDepth == 0 {
			switch {
			case line != prevLine:
				entryCol, entryPending = tokenColumn(tok), false
			case entryPending:
				entryCol, entryPending = tokenColumn(tok), false
			}
		}
		prevLine = line
		switch tok.Type {
		case token.DocumentHeaderType:
			block, flowDepth = nil, 0
			entryCol, entryPending = 1, false
		case token.SequenceStartType, token.MappingStartType:
			flowDepth++
		case token.SequenceEndType, token.MappingEndType:
			if flowDepth > 0 {
				flowDepth--
			}
		case token.SequenceEntryType:
			if flowDepth == 0 {
				block = openBlock(block, blockLevel{col: entryCol, seq: true})
				entryPending = true
			}
		case token.MappingValueType:
			if flowDepth == 0 {
				block = openBlock(block, blockLevel{col: entryCol})
			}
		}
		if depth := len(block) + flowDepth; depth > maxNesting {
			return fmt.Errorf("malformed catalog YAML: nesting deeper than %d levels", maxNesting)
		}
	}
	return nil
}

// openBlock closes every open level next is not nested under, then opens it.
// A sequence entry at the same column as a mapping key is an indentless
// sequence, which is a child of that key's value, so it keeps the mapping.
func openBlock(levels []blockLevel, next blockLevel) []blockLevel {
	for len(levels) > 0 {
		top := levels[len(levels)-1]
		if top.col > next.col || (top.col == next.col && (!next.seq || top.seq)) {
			levels = levels[:len(levels)-1]
			continue
		}
		break
	}
	return append(levels, next)
}

// tokenColumn returns the 1-based column tok starts at.
func tokenColumn(tok *token.Token) int {
	if tok.Position == nil {
		return 1
	}
	return tok.Position.Column
}

// checkAliases refuses the alias shapes the decoder cannot survive. goccy
// resolves an alias to the last anchor of that name anywhere in the document,
// not to the nearest one before it, so it first refuses documents where those
// differ:
//
//   - an anchor name defined twice, as in "x: &a [1]\nz: &a [*b]";
//   - an alias before any anchor of its name, as in "x: &b [*a]\ny: &a [*b]".
//
// With every alias naming exactly one earlier anchor, document order is what
// the decoder follows, and it refuses:
//
//   - an alias inside the node its own anchor marks, as in "a: &a [*a]". That
//     is then the only way aliases can form a cycle, and the decoder follows a
//     cycle until the goroutine stack overflows, which no recover can catch;
//   - aliases that, once expanded, add more than maxAliasExpansion nodes.
//
// Names come from the catalog, so errors quote them to keep control bytes
// inert. Documents that do not parse are left for yaml.Unmarshal to report.
func checkAliases(data []byte) error {
	// Before the parser runs: it builds the AST recursively, allocating
	// quadratically in nesting depth and linearly in the number of tokens, so
	// a small document can exhaust memory before the decoder ever sees it.
	if err := checkLimits(data); err != nil {
		return err
	}
	file, err := parser.ParseBytes(data, 0)
	if err != nil {
		return nil
	}
	anchors := &anchorCollector{defined: map[string]int{}}
	for _, doc := range file.Docs {
		ast.Walk(anchors, doc)
	}
	if anchors.err != nil {
		return anchors.err
	}
	for _, anchor := range anchors.nodes {
		name := anchorName(anchor.Name)
		finder := &aliasFinder{name: name}
		ast.Walk(finder, anchor.Value)
		if finder.found != nil {
			return fmt.Errorf("malformed catalog YAML: alias *%q at line %d refers to the anchor that contains it",
				name, finder.found.GetToken().Position.Line)
		}
	}
	if len(anchors.nodes) == 0 {
		return nil
	}
	var extra int
	counter := &aliasCounter{
		sizes: map[string]int{},
		extra: &extra,
	}
	for _, doc := range file.Docs {
		ast.Walk(counter, doc)
		if extra > maxAliasExpansion {
			return fmt.Errorf("malformed catalog YAML: aliases expand to more than %d extra nodes", maxAliasExpansion)
		}
	}
	return nil
}

// anchorName is the name the decoder files an anchor or alias under: the token's
// value. The node's String() can spell it differently, which would let two
// spellings of one name pass as two names.
func anchorName(n ast.Node) string {
	return n.GetToken().Value
}

// anchorCollector gathers anchors in document order. It records the first
// anchor name defined twice, or the first alias with no anchor of its name
// before it, in err.
type anchorCollector struct {
	nodes   []*ast.AnchorNode
	defined map[string]int // anchor name -> line of its definition
	err     error
}

func (c *anchorCollector) Visit(n ast.Node) ast.Visitor {
	if c.err != nil {
		return nil
	}
	switch n := n.(type) {
	case *ast.AnchorNode:
		name, line := anchorName(n.Name), n.GetToken().Position.Line
		if first, ok := c.defined[name]; ok {
			c.err = fmt.Errorf("malformed catalog YAML: anchor &%q at line %d is already defined at line %d", name, line, first)
			return nil
		}
		c.defined[name] = line
		c.nodes = append(c.nodes, n)
	case *ast.AliasNode:
		if n.Value == nil {
			return c
		}
		if _, ok := c.defined[anchorName(n.Value)]; !ok {
			c.err = fmt.Errorf("malformed catalog YAML: alias *%q at line %d refers to an anchor not defined before it",
				anchorName(n.Value), n.GetToken().Position.Line)
			return nil
		}
	}
	return c
}

type aliasFinder struct {
	name  string
	found ast.Node
}

func (f *aliasFinder) Visit(n ast.Node) ast.Visitor {
	if f.found != nil {
		return nil
	}
	if a, ok := n.(*ast.AliasNode); ok && a.Value != nil && anchorName(a.Value) == f.name {
		f.found = a
		return nil
	}
	return f
}

// aliasCounter walks the AST once in document order, recording each anchor's
// expanded subtree size (checkAliases has made names unique) and accumulating
// the extra nodes added by aliases directly into *extra. Counting extra nodes
// directly avoids subtracting two capped document-wide totals, where a large
// literal prefix would otherwise mask unbounded alias expansion.
// Counts saturate just past maxAliasExpansion so they cannot overflow.
type aliasCounter struct {
	sizes map[string]int
	extra *int
	size  int
}

func (c *aliasCounter) addSize(n int) {
	c.size = min(c.size+n, maxAliasExpansion+2)
}

func (c *aliasCounter) addExtra(n int) {
	*c.extra = min(*c.extra+n, maxAliasExpansion+1)
}

func (c *aliasCounter) Visit(n ast.Node) ast.Visitor {
	if *c.extra > maxAliasExpansion {
		return nil
	}
	switch n := n.(type) {
	case *ast.AnchorNode:
		inner := &aliasCounter{sizes: c.sizes, extra: c.extra}
		ast.Walk(inner, n.Value)
		c.sizes[anchorName(n.Name)] = inner.size
		c.addSize(1 + inner.size)
		return nil
	case *ast.AliasNode:
		size := 1
		if n.Value != nil {
			if s, ok := c.sizes[anchorName(n.Value)]; ok {
				size = s
			}
		}
		if size > 1 {
			c.addExtra(size - 1)
		}
		c.addSize(size)
		return nil
	}
	c.addSize(1)
	return c
}
