package config

import (
	"os"
	"path/filepath"
	"testing"
)

func setupLoggingFor(t *testing.T, writeDir, name string) {
	t.Helper()
	c := Config{WriteDirectory: writeDir, Write: true, LogLevel: "Error"}
	c.SetupLogging(name, false)
	if c.Logger == nil {
		t.Fatal("expected logger to be set")
	}
}

// A target named "owner/repo" logs to one directory named for it.
func TestSetupLogging_TargetNamedWithASeparator(t *testing.T) {
	dir := t.TempDir()
	setupLoggingFor(t, dir, "owner/repo")

	if _, err := os.Stat(filepath.Join(dir, "owner_repo", "owner_repo.log")); err != nil {
		t.Fatalf("log file is not in one directory named for the target: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "owner")); !os.IsNotExist(err) {
		t.Errorf("a directory named owner was created (stat error %v)", err)
	}
}

func TestSetupLogging_TargetNamedWithDotDotStaysInTheWriteDirectory(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "write")
	setupLoggingFor(t, dir, "../escape")

	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "write" {
		t.Fatalf("%s holds %v, want only the write directory", base, entries)
	}
	if _, err := os.Stat(filepath.Join(dir, ".._escape", ".._escape.log")); err != nil {
		t.Errorf("log file is not under the write directory: %v", err)
	}
}

func TestSetupLogging_OrdinaryNameKeepsItsDirectory(t *testing.T) {
	dir := t.TempDir()
	setupLoggingFor(t, dir, "my service-1.2")
	if _, err := os.Stat(filepath.Join(dir, "my service-1.2", "my service-1.2.log")); err != nil {
		t.Fatalf("log for an ordinary name moved: %v", err)
	}
}
