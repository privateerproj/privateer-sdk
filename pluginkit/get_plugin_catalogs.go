package pluginkit

import (
	"fmt"
	"io/fs"
	"path"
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
	dir, err := fs.ReadDir(files, dataDir)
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
	// A self-referencing alias makes the decoder recurse until the goroutine
	// stack overflows, which is fatal and cannot be recovered, so it has to be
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

// checkAliases refuses two alias shapes that the decoder cannot survive:
//
//   - an alias inside the node its own anchor marks, as in "a: &a [*a]". That
//     is the only way aliases can form a cycle, because an anchor must be
//     defined before an alias can name it, and the decoder follows the cycle
//     until the goroutine stack overflows, which no recover can catch;
//   - aliases that, once expanded, add more than maxAliasExpansion nodes.
//
// Documents that do not parse are left for yaml.Unmarshal to report.
func checkAliases(data []byte) error {
	file, err := parser.ParseBytes(data, 0)
	if err != nil {
		return nil
	}
	anchors := &anchorCollector{}
	for _, doc := range file.Docs {
		ast.Walk(anchors, doc)
	}
	for _, anchor := range anchors.nodes {
		name := anchor.Name.String()
		finder := &aliasFinder{name: name}
		ast.Walk(finder, anchor.Value)
		if finder.found != nil {
			return fmt.Errorf("malformed catalog YAML: alias *%s at line %d refers to the anchor that contains it",
				name, finder.found.GetToken().Position.Line)
		}
	}
	if len(anchors.nodes) == 0 {
		return nil
	}
	literal := &nodeCounter{}
	expanded := &nodeCounter{sizes: map[string]int{}}
	for _, doc := range file.Docs {
		ast.Walk(literal, doc)
		ast.Walk(expanded, doc)
	}
	if expanded.total-literal.total > maxAliasExpansion {
		return fmt.Errorf("malformed catalog YAML: aliases expand to more than %d extra nodes", maxAliasExpansion)
	}
	return nil
}

type anchorCollector struct{ nodes []*ast.AnchorNode }

func (c *anchorCollector) Visit(n ast.Node) ast.Visitor {
	if a, ok := n.(*ast.AnchorNode); ok {
		c.nodes = append(c.nodes, a)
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
	if a, ok := n.(*ast.AliasNode); ok && a.Value != nil && a.Value.String() == f.name {
		f.found = a
		return nil
	}
	return f
}

// nodeCounter counts AST nodes. With sizes set, it also counts what each alias
// stands for: the size of the most recent anchor of that name, recorded in
// document order, so nested aliases cost one walk rather than an expansion.
// Totals saturate just past the limit so they cannot overflow.
type nodeCounter struct {
	sizes map[string]int
	total int
}

func (c *nodeCounter) add(n int) {
	c.total = min(c.total+n, 2*maxAliasExpansion+1)
}

func (c *nodeCounter) Visit(n ast.Node) ast.Visitor {
	if c.sizes == nil {
		c.add(1)
		return c
	}
	switch n := n.(type) {
	case *ast.AnchorNode:
		inner := &nodeCounter{sizes: c.sizes}
		ast.Walk(inner, n.Value)
		c.sizes[n.Name.String()] = inner.total
		c.add(1 + inner.total)
		return nil
	case *ast.AliasNode:
		size, ok := c.sizes[n.Value.String()]
		if !ok {
			size = 1
		}
		c.add(size)
		return nil
	}
	c.add(1)
	return c
}
