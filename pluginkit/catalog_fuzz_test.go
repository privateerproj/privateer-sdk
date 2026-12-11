package pluginkit

import (
	"os"
	"path/filepath"
	"testing"
)

// FuzzParseCatalog feeds arbitrary bytes to the one catalog decoder the SDK
// uses for embedded catalogs, the install cache and catalogs pulled from
// grc.store. It must return a catalog or an error, never panic.
func FuzzParseCatalog(f *testing.F) {
	seeds, _ := filepath.Glob(filepath.Join("catalog-test-data", "*", "*.yaml"))
	for _, path := range seeds {
		if data, err := os.ReadFile(path); err == nil {
			f.Add(data)
		}
	}
	f.Add([]byte(""))
	f.Add([]byte("metadata:\n  id: x\n"))
	f.Add([]byte("- just\n- a\n- list\n"))
	f.Add([]byte("controls: !!binary aGVsbG8=\n"))
	f.Add([]byte("a: &a [*a]\n"))
	f.Add([]byte(aliasLadder(9, 9)))
	f.Add([]byte("metadata: {id: [1, {2: 3}]}\n"))

	f.Fuzz(func(t *testing.T, data []byte) {
		catalog, err := ParseCatalog(data)
		if err == nil && catalog == nil {
			t.Fatal("ParseCatalog returned neither a catalog nor an error")
		}
	})
}
