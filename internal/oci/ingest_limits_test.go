package oci

import (
	"fmt"
	"strings"
	"testing"

	"github.com/revanite-io/grc-store-protocol/limits"
	"github.com/revanite-io/grc-store-protocol/pluginspec"
)

// assembleN assembles an index of n platforms, each with its own binary of the
// given size.
func assembleN(t *testing.T, n, binarySize int) *AssembledIndex {
	t.Helper()
	dir := t.TempDir()
	var bins []PlatformBinary
	for i := 0; i < n; i++ {
		content := []byte(fmt.Sprintf("%0*d", binarySize, i))
		bins = append(bins, PlatformBinary{
			OS:         "linux",
			Arch:       fmt.Sprintf("arch%d", i),
			Path:       writeBinary(t, dir, fmt.Sprintf("bin%d", i), content),
			Entrypoint: "plugin",
		})
	}
	idx, err := AssembleIndex(baseParams(bins))
	if err != nil {
		t.Fatal(err)
	}
	return idx
}

func TestHubIngestLimits_FollowTheProtocol(t *testing.T) {
	got := HubIngestLimits()
	want := IngestLimits{
		BlobBytes:    limits.MaxPluginBlobBytes,
		VersionBytes: limits.MaxPluginVersionBytes,
		VersionBlobs: limits.MaxPluginVersionBlobs,
		BinaryBytes:  500 << 20,
	}
	if got != want {
		t.Errorf("HubIngestLimits() = %+v, want %+v", got, want)
	}
}

func TestCheckIngestLimits_OrdinaryPluginPasses(t *testing.T) {
	if err := assembleN(t, 6, 64).CheckIngestLimits(HubIngestLimits()); err != nil {
		t.Fatalf("got %v, want an ordinary plugin under the hub's limits", err)
	}
}

// The darwin universal binary is two children over one blob, counted once.
func TestCheckIngestLimits_SharedBinaryCountsOnce(t *testing.T) {
	fat := writeBinary(t, t.TempDir(), "fat", []byte(strings.Repeat("f", 1000)))
	idx, err := AssembleIndex(baseParams([]PlatformBinary{
		{OS: "darwin", Arch: "amd64", Path: fat, Entrypoint: "plugin"},
		{OS: "darwin", Arch: "arm64", Path: fat, Entrypoint: "plugin"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	// 2 manifests + 2 configs + 1 binary = 5 distinct blobs, 1000 bytes of binary once.
	l := IngestLimits{BlobBytes: 1 << 20, VersionBlobs: 5, VersionBytes: 1 << 20}
	if err := idx.CheckIngestLimits(l); err != nil {
		t.Fatalf("got %v, want the shared binary counted once", err)
	}
	l.VersionBlobs = 4
	if err := idx.CheckIngestLimits(l); err == nil || !strings.Contains(err.Error(), "5 distinct blobs") {
		t.Fatalf("got %v, want 5 distinct blobs reported", err)
	}
}

func TestCheckIngestLimits_TooManyBlobs(t *testing.T) {
	idx := assembleN(t, 4, 16) // 4 manifests + 4 configs + 4 binaries
	l := IngestLimits{BlobBytes: 1 << 20, VersionBytes: 1 << 30, VersionBlobs: 11}
	err := idx.CheckIngestLimits(l)
	if err == nil || !strings.Contains(err.Error(), "12 distinct blobs") || !strings.Contains(err.Error(), "at most 11") {
		t.Fatalf("got %v, want 12 distinct blobs over a limit of 11", err)
	}
	l.VersionBlobs = 12
	if err := idx.CheckIngestLimits(l); err != nil {
		t.Fatalf("got %v, want exactly the limit accepted", err)
	}
}

func TestCheckIngestLimits_TotalSize(t *testing.T) {
	idx := assembleN(t, 3, 10_000)
	var total int64
	for _, m := range idx.Manifests {
		total += int64(len(m.Data))
	}
	for _, b := range idx.Blobs {
		total += int64(len(b.Data))
	}
	l := IngestLimits{BlobBytes: 1 << 20, VersionBlobs: 64, VersionBytes: total}
	if err := idx.CheckIngestLimits(l); err != nil {
		t.Fatalf("got %v, want exactly the limit accepted", err)
	}
	l.VersionBytes = total - 1
	err := idx.CheckIngestLimits(l)
	if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("%d bytes in all", total)) {
		t.Fatalf("got %v, want the total reported", err)
	}
}

// The binary layer is not a non-binary blob: the per-blob cap must not apply
// to it, only the version totals.
func TestCheckIngestLimits_BlobCapIgnoresBinaries(t *testing.T) {
	idx := assembleN(t, 1, 50_000)
	l := IngestLimits{BlobBytes: 10_000, VersionBlobs: 64, VersionBytes: 1 << 30}
	if err := idx.CheckIngestLimits(l); err != nil {
		t.Fatalf("got %v, want a 50 KB binary under a 10 KB blob cap accepted", err)
	}
}

// sizedIndex is an AssembledIndex with blobs of exactly the given sizes, for
// checking which blob a cap is reported against.
func sizedIndex(indexSize, manifestSize, configSize int) *AssembledIndex {
	mk := func(mediaType string, size int, fill byte) blob {
		return newBlob(mediaType, []byte(strings.Repeat(string(fill), size)))
	}
	return &AssembledIndex{
		Index:     mk("application/vnd.oci.image.index.v1+json", indexSize, 'i'),
		Manifests: []blob{mk("application/vnd.oci.image.manifest.v1+json", manifestSize, 'm')},
		Blobs:     []blob{mk(MediaTypePluginConfig, configSize, 'c'), mk(MediaTypePluginBinary, 1, 'b')},
	}
}

func TestCheckIngestLimits_NamesTheBlobOverTheCap(t *testing.T) {
	l := IngestLimits{BlobBytes: 100, VersionBlobs: 64, VersionBytes: 1 << 30}
	for _, tc := range []struct {
		name string
		idx  *AssembledIndex
		want string
	}{
		{"index", sizedIndex(101, 10, 10), "the index is 101 bytes"},
		{"child manifest", sizedIndex(10, 101, 10), "a child manifest"},
		{"config blob", sizedIndex(10, 10, 101), "a plugin config blob"},
		{"all at the cap", sizedIndex(100, 100, 100), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.idx.CheckIngestLimits(l)
			switch {
			case tc.want == "" && err != nil:
				t.Fatalf("got %v, want a blob exactly at the cap accepted", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("got %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

// A config blob over the hub's real cap, built the way it happens: an
// evaluates list far larger than any catalog's requirements.
func TestCheckIngestLimits_ConfigBlobOverTheHubsCap(t *testing.T) {
	ids := make([]string, 0, 450_000)
	for i := 0; i < 450_000; i++ {
		ids = append(ids, fmt.Sprintf("R%07d", i))
	}
	dir := t.TempDir()
	p := baseParams([]PlatformBinary{{OS: "linux", Arch: "amd64", Path: writeBinary(t, dir, "bin", []byte("x")), Entrypoint: "plugin"}})
	p.Evaluates = []pluginspec.Evaluate{{Catalog: "ossf/osps.baseline", CatalogVersion: "2025.02", RequirementIDs: ids}}
	idx, err := AssembleIndex(p)
	if err != nil {
		t.Fatal(err)
	}
	err = idx.CheckIngestLimits(HubIngestLimits())
	if err == nil || !strings.Contains(err.Error(), "plugin config blob") || !strings.Contains(err.Error(), "at most 4194304 bytes") {
		t.Fatalf("got %v, want the config blob over the hub's 4 MiB cap", err)
	}
}

// The hub does not read the binary, so it would accept this one, but pvtr
// install refuses to fetch a binary over MaxBinaryBytes.
func TestCheckIngestLimits_BinaryTheInstallerWouldRefuse(t *testing.T) {
	idx := assembleN(t, 2, 1000)
	l := IngestLimits{BlobBytes: 1 << 20, VersionBlobs: 64, VersionBytes: 1 << 30, BinaryBytes: 999}
	err := idx.CheckIngestLimits(l)
	if err == nil || !strings.Contains(err.Error(), "could be published but not installed") || !strings.Contains(err.Error(), "over 999 bytes") {
		t.Fatalf("got %v, want the installer's binary cap reported", err)
	}
	l.BinaryBytes = 1000
	if err := idx.CheckIngestLimits(l); err != nil {
		t.Fatalf("got %v, want a binary exactly at the cap accepted", err)
	}
	l.BinaryBytes = 0
	if err := idx.CheckIngestLimits(IngestLimits{BlobBytes: 1 << 20, VersionBlobs: 64, VersionBytes: 1 << 30}); err != nil {
		t.Fatalf("got %v, want no binary cap when BinaryBytes is zero", err)
	}
}
