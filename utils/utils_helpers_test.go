package utils

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestPointerHelpersReturnCopies(t *testing.T) {
	b, s, i := true, "value", int64(7)
	bp, sp, ip := BoolPtr(b), StringPtr(s), Int64Ptr(i)
	if *bp != b || *sp != s || *ip != i {
		t.Fatalf("got %v %q %d", *bp, *sp, *ip)
	}
	// Writing through a pointer must not reach the caller's variable.
	*bp, *sp, *ip = false, "changed", 8
	if !b || s != "value" || i != 7 {
		t.Errorf("caller's values changed: %v %q %d", b, s, i)
	}
}

func TestJSON(t *testing.T) {
	got := string(JSON(map[string]any{"b": 2, "a": []int{1}}))
	want := "{\n  \"a\": [\n    1\n  ],\n  \"b\": 2\n}"
	if got != want {
		t.Errorf("JSON = %q, want %q", got, want)
	}
}

func TestFindStringAndStringSliceContains(t *testing.T) {
	list := []string{"a", "b", "a", ""}
	for val, index := range map[string]int{"a": 0, "b": 1, "": 3, "A": -1, "c": -1} {
		found := index >= 0
		if i, ok := FindString(list, val); i != index || ok != found {
			t.Errorf("FindString(%q) = %d, %t; want %d, %t", val, i, ok, index, found)
		}
		if got := StringSliceContains(list, val); got != found {
			t.Errorf("StringSliceContains(%q) = %t, want %t", val, got, found)
		}
	}
	if i, ok := FindString(nil, "a"); i != -1 || ok || StringSliceContains(nil, "a") {
		t.Error("nothing is found in a nil slice")
	}
}

// The caller helpers are defined by how far up the stack they look, so each is
// read from a known depth.
func callerNames() (self, parent string) { return CallerName(0), CallerName(1) }

func callerPath() string { return CallerPath(0) }

func fileLineOfMyCaller() (string, int) { return CallerFileLine() }

func TestCallerHelpers(t *testing.T) {
	self, parent := callerNames()
	if self != "callerNames" || parent != "TestCallerHelpers" {
		t.Errorf("CallerName = %q, %q", self, parent)
	}
	if got := callerPath(); !strings.HasSuffix(got, "/utils.callerPath") {
		t.Errorf("CallerPath = %q", got)
	}

	// CallerFileLine reports where the function that called it was called from.
	_, _, line, _ := runtime.Caller(0)
	file, got := fileLineOfMyCaller()
	if filepath.Base(file) != "utils_helpers_test.go" || got != line+1 {
		t.Errorf("CallerFileLine = %s:%d, want line %d", file, got, line+1)
	}
}

func TestReformatError(t *testing.T) {
	cause := errors.New("disk full")
	err := ReformatError("writing %s: %w", "results", cause)
	if got := err.Error(); got != "[ERROR] writing results: disk full" {
		t.Errorf("error = %q", got)
	}
	if !errors.Is(err, cause) {
		t.Error("%w must keep the cause")
	}
	// A plain message with no arguments is not a format string, so a
	// literal % in it must survive unchanged.
	if got := ReformatError("100% done").Error(); got != "[ERROR] 100% done" {
		t.Errorf("plain message error = %q", got)
	}
}

func TestReplaceBytes(t *testing.T) {
	input := []byte("a-b-a")
	if got := string(ReplaceBytesValue(input, "a", "x")); got != "x-b-x" {
		t.Errorf("ReplaceBytesValue = %q", got)
	}
	replacer := strings.NewReplacer("a", "b", "b", "a")
	// A replacer swaps in one pass, so replaced text is not replaced again.
	if got := string(ReplaceBytesMultipleValues(input, replacer)); got != "b-a-b" {
		t.Errorf("ReplaceBytesMultipleValues = %q", got)
	}
	if string(input) != "a-b-a" {
		t.Errorf("the input was changed: %q", input)
	}
}

func TestGetExecutableName(t *testing.T) {
	path, err := os.Executable()
	if err != nil {
		t.Skipf("no executable path: %v", err)
	}
	base := filepath.Base(path)
	if got, want := GetExecutableName(), strings.TrimSuffix(base, filepath.Ext(base)); got != want {
		t.Errorf("GetExecutableName = %q, want %q", got, want)
	}
}

func TestWriteAllowed_ADirectory(t *testing.T) {
	dir := t.TempDir()
	err := WriteAllowed(dir)
	if err == nil || !strings.Contains(err.Error(), dir) {
		t.Errorf("err = %v, want one naming %s", err, dir)
	}
}

// A failed write must leave the target as it was and no temporary file behind.
func TestWriteFileAtomic_Failures(t *testing.T) {
	t.Run("missing directory", func(t *testing.T) {
		err := WriteFileAtomic(filepath.Join(t.TempDir(), "none", "file"), []byte("x"), 0o600)
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("err = %v, want fs.ErrNotExist", err)
		}
	})
	t.Run("target is a directory", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "taken")
		if err := os.MkdirAll(filepath.Join(target, "kept"), 0o755); err != nil {
			t.Fatal(err)
		}
		err := WriteFileAtomic(target, []byte("x"), 0o600)
		if err == nil || !strings.Contains(err.Error(), "renaming") {
			t.Fatalf("err = %v, want a rename failure", err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		if !slices.Equal(names, []string{"taken"}) {
			t.Errorf("directory holds %v, want only the target", names)
		}
		if _, err := os.Stat(filepath.Join(target, "kept")); err != nil {
			t.Errorf("the target was changed: %v", err)
		}
	})
}
