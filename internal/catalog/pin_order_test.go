package catalog

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/privateerproj/privateer-sdk/internal/verify"
	"github.com/privateerproj/privateer-sdk/pluginkit"
)

var pinOrderCatalog = pluginkit.CatalogCoordinate{Namespace: "openssf", ID: "osps-baseline", Version: "v1"}

// signedSource serves every catalog as signed by signer and counts the fetches.
type signedSource struct {
	signer  string
	fetches int
}

func (s *signedSource) Fetch(context.Context, pluginkit.CatalogCoordinate) (*verify.VerifiedCatalog, error) {
	s.fetches++
	return &verify.VerifiedCatalog{YAML: []byte("title: baseline\n"), SignerIdentity: s.signer}, nil
}

func install(dir string, src Source) error {
	_, err := Install(context.Background(), io.Discard, src, dir, []pluginkit.CatalogCoordinate{pinOrderCatalog})
	return err
}

func assertPinned(t *testing.T, dir, want string) {
	t.Helper()
	got, err := os.ReadFile(pluginkit.CatalogPinPath(dir, pinOrderCatalog))
	if err != nil {
		t.Fatalf("reading the pin: %v", err)
	}
	if strings.TrimSpace(string(got)) != want {
		t.Errorf("pin = %q, want %q", got, want)
	}
}

// Retrying after a failed pin write must still end with the catalog pinned.
// The directory is read-only, so reading the pin finds nothing and writing it
// fails, which is the case a full disk or an interrupted run leaves behind.
func TestInstall_RetryAfterAFailedPinWritePins(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("a read-only directory does not stop writes here")
	}
	dir, src := t.TempDir(), &signedSource{signer: "publisher"}
	catalogDir := filepath.Dir(pluginkit.CatalogCachePath(dir, pinOrderCatalog))
	if err := os.MkdirAll(catalogDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(catalogDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(catalogDir, 0o755) })

	err := install(dir, src)

	if err == nil || !strings.Contains(err.Error(), "saving catalog signer pin") {
		t.Fatalf("err = %v, want the pin write to fail", err)
	}
	if err := os.Chmod(catalogDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := install(dir, src); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if src.fetches != 2 {
		t.Errorf("fetched %d times, want the retry to fetch again", src.fetches)
	}
	assertPinned(t, dir, "publisher")
}

// A pin written after Fetch looked, as by a concurrent first install, is not
// overwritten, and a catalog from another signer is not cached beside it.
func TestInstall_RefusesASignerThePinDoesNotName(t *testing.T) {
	dir := t.TempDir()
	if err := install(dir, &signedSource{signer: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(pluginkit.CatalogCachePath(dir, pinOrderCatalog)); err != nil {
		t.Fatal(err)
	}

	err := install(dir, &signedSource{signer: "second"})

	if !errors.Is(err, verify.ErrIdentityMismatch) {
		t.Errorf("err = %v, want ErrIdentityMismatch", err)
	}
	if _, err := os.Stat(pluginkit.CatalogCachePath(dir, pinOrderCatalog)); !os.IsNotExist(err) {
		t.Errorf("the refused catalog was cached: %v", err)
	}
	assertPinned(t, dir, "first")
}

// A catalog with no signer identity has nothing to pin and is still cached.
func TestInstall_NoSignerIdentityCachesWithoutAPin(t *testing.T) {
	dir := t.TempDir()

	if err := install(dir, &signedSource{}); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(pluginkit.CatalogCachePath(dir, pinOrderCatalog)); err != nil {
		t.Errorf("the catalog was not cached: %v", err)
	}
	if _, err := os.Stat(pluginkit.CatalogPinPath(dir, pinOrderCatalog)); !os.IsNotExist(err) {
		t.Errorf("want no pin file, got %v", err)
	}
}
