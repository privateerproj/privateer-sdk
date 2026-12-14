package catalog

import (
	"context"
	"io"
	"os"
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

// block puts a directory where path's file goes, so writing it fails.
func block(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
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
func TestInstall_RetryAfterAFailedPinWritePins(t *testing.T) {
	dir, src := t.TempDir(), &signedSource{signer: "publisher"}
	pinPath := pluginkit.CatalogPinPath(dir, pinOrderCatalog)
	block(t, pinPath)

	if err := install(dir, src); err == nil {
		t.Fatal("expected the install to fail while the pin cannot be written")
	}
	if _, err := os.Stat(pluginkit.CatalogCachePath(dir, pinOrderCatalog)); !os.IsNotExist(err) {
		t.Errorf("the catalog was cached without its pin: %v", err)
	}
	if err := os.RemoveAll(pinPath); err != nil {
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

// An existing pin is never overwritten by what a later fetch reports. The real
// Fetcher refuses another signer; Install must not replace the pin either way.
func TestInstall_KeepsAnExistingPin(t *testing.T) {
	dir := t.TempDir()
	if err := install(dir, &signedSource{signer: "first"}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(pluginkit.CatalogCachePath(dir, pinOrderCatalog)); err != nil {
		t.Fatal(err)
	}

	if err := install(dir, &signedSource{signer: "second"}); err != nil {
		t.Fatal(err)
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
