package pluginkit

import (
	"path/filepath"
	"strings"
	"testing"
)

// FuzzParseCatalogCoordinate checks that an accepted catalog coordinate
// round-trips through String and maps to cache files inside
// <binaries>/catalogs, since each segment becomes a directory or file name.
func FuzzParseCatalogCoordinate(f *testing.F) {
	for _, seed := range []string{
		"openssf/osps-baseline@v2026.08.26",
		" openssf/osps-baseline ",
		"finos/ccc.objstor.cn@1.0.0",
		"osps-baseline", "openssf/osps-baseline@../etc", "openssf/a/b@1",
		"/x@1", "x/@1", "x/y@", "x/y@@1", "../x/y@1", "x/..@1", "",
	} {
		f.Add(seed)
	}
	binaries := filepath.Join(f.TempDir(), "bin")
	catalogs := filepath.Join(binaries, "catalogs") + string(filepath.Separator)

	f.Fuzz(func(t *testing.T, s string) {
		c, err := ParseCatalogCoordinate(s)
		if err != nil {
			return
		}
		again, err := ParseCatalogCoordinate(c.String())
		if err != nil || again != c {
			t.Fatalf("%q parsed to %+v, but its String %q parsed to %+v (err %v)", s, c, c.String(), again, err)
		}
		if c.Repository() != c.Namespace+"/"+c.ID {
			t.Fatalf("Repository() = %q for %+v", c.Repository(), c)
		}
		for name, p := range map[string]string{
			"cache path": CatalogCachePath(binaries, c),
			"pin path":   CatalogPinPath(binaries, c),
		} {
			if !strings.HasPrefix(p, catalogs) {
				t.Fatalf("%s %q for %q is outside %q", name, p, s, catalogs)
			}
			rel, _ := filepath.Rel(catalogs, p)
			if want := filepath.Join(c.Namespace, c.ID); !strings.HasPrefix(rel, want+string(filepath.Separator)) {
				t.Fatalf("%s %q for %q is not under %q", name, p, s, want)
			}
		}
	})
}
