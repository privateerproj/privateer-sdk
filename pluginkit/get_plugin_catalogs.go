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
	"github.com/goccy/go-yaml/parser"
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
	if len(anchors.nodes) == 0 {
		return nil
	}
	if len(anchors.nodes) > maxAnchors {
		return fmt.Errorf("malformed catalog YAML: more than %d anchors", maxAnchors)
	}
	var selfAlias error
	finder := &selfAliasFinder{err: &selfAlias}
	for _, doc := range file.Docs {
		ast.Walk(finder, doc)
	}
	if selfAlias != nil {
		return selfAlias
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

// maxAnchors bounds how many anchors a catalog may define. Sizing an anchor's
// expanded subtree needs a walk of that subtree, so n nested anchors cost
// O(n²) walks; real catalogs use few anchors, if any.
const maxAnchors = 256

// selfAliasFinder refuses an alias that refers to an anchor containing it: a
// decoder follows that cycle until the goroutine stack overflows, which no
// recover can catch. It carries the anchors open on the current path down the
// walk (each Visit returns a child visitor), so one pass covers the document
// instead of one walk per anchor.
type selfAliasFinder struct {
	scope *anchorScope
	// err is shared by every visitor the walk derives, so the first match
	// stops the rest and is seen by the caller.
	err *error
}

// anchorScope is one open anchor on the path, innermost first.
type anchorScope struct {
	name   string
	parent *anchorScope
}

func (f *selfAliasFinder) Visit(n ast.Node) ast.Visitor {
	if *f.err != nil {
		return nil
	}
	switch n := n.(type) {
	case *ast.AnchorNode:
		return &selfAliasFinder{scope: &anchorScope{name: anchorName(n.Name), parent: f.scope}, err: f.err}
	case *ast.AliasNode:
		if n.Value == nil {
			return f
		}
		name := anchorName(n.Value)
		for s := f.scope; s != nil; s = s.parent {
			if s.name == name {
				*f.err = fmt.Errorf("malformed catalog YAML: alias *%q at line %d refers to the anchor that contains it",
					name, n.GetToken().Position.Line)
				return nil
			}
		}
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
