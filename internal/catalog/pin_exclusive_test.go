package catalog

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/privateerproj/privateer-sdk/internal/verify"
	"github.com/privateerproj/privateer-sdk/pluginkit"
)

func TestWriteCatalogPin_NeverReplaces(t *testing.T) {
	path := pluginkit.CatalogPinPath(t.TempDir(), pinOrderCatalog)
	if err := writeCatalogPin(path, "first"); err != nil {
		t.Fatalf("writeCatalogPin: %v", err)
	}

	err := writeCatalogPin(path, "second")

	if !errors.Is(err, fs.ErrExist) {
		t.Errorf("err = %v, want fs.ErrExist", err)
	}
	if pin, err := readCatalogPin(path); err != nil || pin != "first" {
		t.Errorf("pin = %q, %v; want first", pin, err)
	}
	// No temporary file is left behind.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Errorf("directory holds %v (%v), want only the pin", entries, err)
	}
}

// servedBy returns each signer's own catalog, so what was cached shows who
// cached it.
type servedBy struct {
	signer  string
	fetches int
}

func (s *servedBy) Fetch(context.Context, pluginkit.CatalogCoordinate) (*verify.VerifiedCatalog, error) {
	s.fetches++
	return &verify.VerifiedCatalog{YAML: []byte("title: " + s.signer + "\n"), SignerIdentity: s.signer}, nil
}

// Many first installs at once: one signer is pinned, the cached catalog is that
// signer's, and every other install that fetched is refused.
func TestInstall_ConcurrentFirstInstallsAgreeOnOnePin(t *testing.T) {
	for range 20 {
		dir := t.TempDir()
		const installs = 8
		var wg sync.WaitGroup
		start := make(chan struct{})
		sources := make([]*servedBy, installs)
		results := make([]error, installs)
		for i := range installs {
			sources[i] = &servedBy{signer: fmt.Sprintf("signer-%d", i)}
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				results[i] = install(dir, sources[i])
			}()
		}
		close(start)
		wg.Wait()

		pin, err := readCatalogPin(pluginkit.CatalogPinPath(dir, pinOrderCatalog))
		if err != nil {
			t.Fatalf("reading the pin: %v", err)
		}
		cached, err := os.ReadFile(pluginkit.CatalogCachePath(dir, pinOrderCatalog))
		if err != nil || string(cached) != "title: "+pin+"\n" {
			t.Fatalf("cached %q (%v), but %s is pinned", cached, err, pin)
		}
		for i, err := range results {
			switch {
			case sources[i].signer == pin:
				if err != nil {
					t.Errorf("the pinned signer's install failed: %v", err)
				}
			// An install that found the catalog cached fetched nothing.
			case sources[i].fetches == 0:
				if err != nil {
					t.Errorf("%s had nothing to do but failed: %v", sources[i].signer, err)
				}
			case !errors.Is(err, verify.ErrIdentityMismatch):
				t.Errorf("%s: err = %v, want a mismatch", sources[i].signer, err)
			}
		}
	}
}

// A pin path that is taken but reads as nothing, such as a link to nowhere,
// must not leave a catalog cached without a pin.
func TestInstall_APinThatCannotBeReadCachesNothing(t *testing.T) {
	dir := t.TempDir()
	pinPath := pluginkit.CatalogPinPath(dir, pinOrderCatalog)
	if err := os.MkdirAll(filepath.Dir(pinPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "nowhere"), pinPath); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}

	err := install(dir, &servedBy{signer: "publisher"})

	if err == nil || !strings.Contains(err.Error(), "exists but cannot be read") {
		t.Errorf("err = %v, want a refusal", err)
	}
	if _, err := os.Stat(pluginkit.CatalogCachePath(dir, pinOrderCatalog)); !os.IsNotExist(err) {
		t.Errorf("a catalog was cached without a pin: %v", err)
	}
}
