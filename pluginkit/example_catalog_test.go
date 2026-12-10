package pluginkit_test

import (
	"fmt"
	"path/filepath"

	"github.com/privateerproj/privateer-sdk/pluginkit"
)

// A catalog coordinate names a control catalog published on grc.store, in
// the form <namespace>/<id>@<version>.
func ExampleParseCatalogCoordinate() {
	c, err := pluginkit.ParseCatalogCoordinate("openssf/osps-baseline@v2026.08.26")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println("namespace:", c.Namespace)
	fmt.Println("id:", c.ID)
	fmt.Println("version:", c.Version)
	// Output:
	// namespace: openssf
	// id: osps-baseline
	// version: v2026.08.26
}

// The version is optional, so a policy.catalogs entry can name a catalog
// without pinning it. Surrounding whitespace is ignored.
func ExampleParseCatalogCoordinate_withoutVersion() {
	c, err := pluginkit.ParseCatalogCoordinate("  openssf/osps-baseline  ")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Printf("%q %q\n", c.Repository(), c.Version)
	// Output:
	// "openssf/osps-baseline" ""
}

// Every segment becomes a directory or file name in the install cache, so
// anything that is not a plain path component is refused.
func ExampleParseCatalogCoordinate_invalid() {
	for _, s := range []string{
		"osps-baseline",                // no namespace
		"openssf/osps-baseline@../etc", // path traversal in the version
		"openssf/a/b@1",                // too many segments
		"/osps-baseline@1",             // empty namespace
	} {
		_, err := pluginkit.ParseCatalogCoordinate(s)
		fmt.Println(err)
	}
	// Output:
	// "osps-baseline" is not a grc.store catalog coordinate; want <namespace>/<id>@<version>
	// invalid version "../etc" in catalog coordinate "openssf/osps-baseline@../etc"
	// invalid segment "a/b" in catalog coordinate "openssf/a/b@1"
	// invalid segment "" in catalog coordinate "/osps-baseline@1"
}

// String returns the canonical form, leaving out "@" when there is no
// version, so a parsed coordinate prints the way it was written.
func ExampleCatalogCoordinate_String() {
	pinned := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v2026.08.26"}
	floating := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline"}
	fmt.Println(pinned)
	fmt.Println(floating)
	// Output:
	// openssf/osps-baseline@v2026.08.26
	// openssf/osps-baseline
}

// Repository is the catalog's OCI repository path on the grc.store registry.
func ExampleCatalogCoordinate_Repository() {
	c := pluginkit.CatalogCoordinate{Namespace: "finos", ID: "ccc-storage", Version: "v1.0.0"}
	fmt.Println(c.Repository())
	// Output:
	// finos/ccc-storage
}

// CatalogCachePath and CatalogPinPath give the files `pvtr install` writes and
// a plugin reads, under the binaries directory. Both the installer and the
// plugin call them, so the layout cannot drift between the two.
func ExampleCatalogCachePath() {
	binaries := filepath.Join("home", "me", ".privateer", "bin")
	c := pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v2026.08.26"}

	fmt.Println(filepath.ToSlash(pluginkit.CatalogCachePath(binaries, c)))
	fmt.Println(filepath.ToSlash(pluginkit.CatalogPinPath(binaries, c)))
	// Output:
	// home/me/.privateer/bin/catalogs/openssf/osps-baseline/v2026.08.26.yaml
	// home/me/.privateer/bin/catalogs/openssf/osps-baseline/.signer
}

// ParseCatalog decodes one Gemara control catalog, the same way the SDK reads
// catalogs embedded in a plugin, from the install cache, or from grc.store.
func ExampleParseCatalog() {
	data := []byte(`
title: Example Catalog
metadata:
  id: EXAMPLE
  author:
    id: example-org
    name: Example Org
    type: Human
controls:
  - id: EX.C01
    title: Encrypt data in transit
    assessment-requirements:
      - id: EX.C01.TR01
        text: All traffic MUST use TLS 1.2 or higher.
        applicability: [public]
      - id: EX.C01.TR02
        text: Plain HTTP requests MUST be refused.
        applicability: [public, internal]
  - id: EX.C02
    title: Protect the default branch
    assessment-requirements:
      - id: EX.C02.TR01
        text: Force pushes to the default branch MUST be blocked.
        applicability: [internal]
`)
	catalog, err := pluginkit.ParseCatalog(data)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(catalog.Metadata.Id, "-", catalog.Title)
	for _, control := range catalog.Controls {
		fmt.Println(control.Id, control.Title)
		for _, req := range control.AssessmentRequirements {
			fmt.Println("  ", req.Id, req.Applicability)
		}
	}
	// Output:
	// EXAMPLE - Example Catalog
	// EX.C01 Encrypt data in transit
	//    EX.C01.TR01 [public]
	//    EX.C01.TR02 [public internal]
	// EX.C02 Protect the default branch
	//    EX.C02.TR01 [internal]
}

// A document that does not match the catalog schema comes back as an error.
func ExampleParseCatalog_invalid() {
	_, err := pluginkit.ParseCatalog([]byte("controls: not-a-list\n"))
	fmt.Println(err != nil)
	// Output:
	// true
}
