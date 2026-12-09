package install

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// stubPlugin writes a shell script standing in for a plugin binary.
func stubPlugin(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("stub plugins are shell scripts")
	}
	path := filepath.Join(t.TempDir(), "plugin")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadDeclaredCatalogs(t *testing.T) {
	tests := []struct {
		name    string
		script  string
		want    []string
		wantErr string
	}{
		{
			// A current plugin with no Publisher: only --catalogs-only succeeds.
			name: "catalogs-only supported",
			script: `[ "$2" = "--catalogs-only" ] || { echo "no Publisher" >&2; exit 3; }
echo '{"coordinate":"","license":"","catalogs":["openssf/osps-baseline@v1"],"evaluates":null}'`,
			want: []string{"openssf/osps-baseline@v1"},
		},
		{
			// A plugin built before the flag rejects it but has a full manifest.
			name: "older plugin falls back to the full manifest",
			script: `[ "$2" = "--catalogs-only" ] && { echo "unknown flag: --catalogs-only" >&2; exit 1; }
echo '{"coordinate":"acme/p","license":"MIT","catalogs":["acme/cat@v2"],"evaluates":[]}'`,
			want: []string{"acme/cat@v2"},
		},
		{
			// An older plugin with no Publisher fails both ways; the error is
			// the full manifest's, which names what is missing.
			name: "older plugin without Publisher",
			script: `[ "$2" = "--catalogs-only" ] && { echo "unknown flag: --catalogs-only" >&2; exit 1; }
echo "plugin declares no grc.store Publisher" >&2; exit 3`,
			wantErr: "no grc.store Publisher",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadDeclaredCatalogs(context.Background(), stubPlugin(t, tc.script))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want an error containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
