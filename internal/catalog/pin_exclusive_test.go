package catalog

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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

// Many first installs at once: one signer is pinned, and only installs from it
// succeed.
func TestInstall_ConcurrentFirstInstallsAgreeOnOnePin(t *testing.T) {
	for range 20 {
		dir := t.TempDir()
		const installs = 8
		var wg sync.WaitGroup
		results := make([]error, installs)
		for i := range installs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				results[i] = install(dir, &signedSource{signer: fmt.Sprintf("signer-%d", i)})
			}()
		}
		wg.Wait()

		pin, err := readCatalogPin(pluginkit.CatalogPinPath(dir, pinOrderCatalog))
		if err != nil {
			t.Fatalf("reading the pin: %v", err)
		}
		for i, err := range results {
			winner := pin == fmt.Sprintf("signer-%d", i)
			switch {
			case winner && err != nil:
				t.Errorf("the pinned signer's install failed: %v", err)
			// A late install finds the catalog cached and has nothing to do.
			case !winner && err != nil && !errors.Is(err, verify.ErrIdentityMismatch):
				t.Errorf("signer-%d: err = %v, want a mismatch", i, err)
			}
		}
	}
}
