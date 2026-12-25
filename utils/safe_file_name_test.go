package utils

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeFileName(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{"plain", "my-service", "my-service"},
		{"already one element keeps its name", "my service v1.2", "my service v1.2"},
		{"dots inside are kept", "a.b.c", "a.b.c"},
		{"leading dot is kept", ".hidden", ".hidden"},
		{"owner and repo", "owner/repo", "owner_repo"},
		{"several levels", "a/b/c", "a_b_c"},
		{"backslash", `owner\repo`, "owner_repo"},
		{"parent directory", "../escape", ".._escape"},
		{"parent directory at the end", "x/..", "x_.."},
		{"absolute path", "/etc/passwd", "_etc_passwd"},
		{"windows drive path", `C:\Windows`, "C:_Windows"},
		{"nul", "a\x00b", "a_b"},
		{"dot", ".", "_"},
		{"dot dot", "..", "_"},
		{"empty", "", "_"},
		{"only a separator", "/", "_"},
		{"unicode", "dienst/übersicht", "dienst_übersicht"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := SafeFileName(tc.in); got != tc.want {
				t.Errorf("SafeFileName(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// Whatever the input, the result is one path element that stays under the
// directory it is joined to.
func TestSafeFileName_StaysUnderItsDirectory(t *testing.T) {
	inputs := []string{"", ".", "..", "/", "//", "../..", "a/../../b", "..\\..\\x", "a/./b", "./x", "x/", "/x", "\x00", "....//....//", "a\x00/../b"}
	base := filepath.Join(string(filepath.Separator), "write")
	for _, in := range inputs {
		got := SafeFileName(in)
		if strings.ContainsAny(got, `/\`) || strings.Contains(got, "\x00") {
			t.Errorf("SafeFileName(%q) = %q contains a separator or NUL", in, got)
		}
		if got == "" || got == "." || got == ".." {
			t.Errorf("SafeFileName(%q) = %q is not a usable name", in, got)
		}
		joined := filepath.Join(base, got)
		if filepath.Dir(joined) != base {
			t.Errorf("SafeFileName(%q) = %q joins to %q, which is not directly under %q", in, got, joined, base)
		}
	}
}

func TestSafeFileName_IsIdempotent(t *testing.T) {
	for _, in := range []string{"owner/repo", "../x", "", "a b", "..", `a\b`} {
		once := SafeFileName(in)
		if twice := SafeFileName(once); twice != once {
			t.Errorf("SafeFileName(SafeFileName(%q)) = %q, want %q", in, twice, once)
		}
	}
}

func FuzzSafeFileName(f *testing.F) {
	for _, seed := range []string{"", "..", "a/b", `a\b`, "a\x00b", "normal"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		got := SafeFileName(in)
		if strings.ContainsAny(got, "/\\\x00") || got == "" || got == "." || got == ".." {
			t.Fatalf("SafeFileName(%q) = %q", in, got)
		}
	})
}
