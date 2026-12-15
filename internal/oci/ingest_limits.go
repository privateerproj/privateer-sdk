package oci

import (
	"fmt"

	"github.com/opencontainers/go-digest"
	"github.com/revanite-io/grc-store-protocol/limits"
)

// IngestLimits are the caps on one plugin version that a publisher must stay
// under: the hub's, which reject it after the push, and the installer's cap on
// a binary, which publishes it but leaves nobody able to install it. The hub's
// values come from the protocol's limits package; the type exists so tests can
// use small ones.
type IngestLimits struct {
	// BlobBytes caps each non-binary blob: the index, each child manifest and
	// each config blob.
	BlobBytes int64
	// VersionBytes and VersionBlobs cap the distinct blobs the index and the
	// child manifests name, each counted once, binaries included.
	VersionBytes int64
	VersionBlobs int
	// BinaryBytes caps each binary layer. It is the installer's cap, not the
	// hub's: the hub accepts a larger binary, but `pvtr install` refuses to
	// fetch it. Zero means no cap.
	BinaryBytes int64
}

// HubIngestLimits returns the limits the hub enforces today.
func HubIngestLimits() IngestLimits {
	return IngestLimits{
		BlobBytes:    limits.MaxPluginBlobBytes,
		VersionBytes: limits.MaxPluginVersionBytes,
		VersionBlobs: limits.MaxPluginVersionBlobs,
		BinaryBytes:  MaxBinaryBytes,
	}
}

// CheckIngestLimits reports the first limit this index would break. The hub
// answers a plugin over its limits with 413 or 422 once the index has been
// pushed and signed, which strands both in the registry, so a publisher checks
// first. Pure: it reads the assembled blobs and touches no network.
func (idx *AssembledIndex) CheckIngestLimits(l IngestLimits) error {
	if int64(len(idx.Index.Data)) > l.BlobBytes {
		return fmt.Errorf("the index is %d bytes; the hub accepts at most %d bytes for it", len(idx.Index.Data), l.BlobBytes)
	}
	for _, m := range idx.Manifests {
		if int64(len(m.Data)) > l.BlobBytes {
			return fmt.Errorf("a child manifest (%s) is %d bytes; the hub accepts at most %d bytes for one", m.Digest, len(m.Data), l.BlobBytes)
		}
	}

	distinct := map[digest.Digest]int64{}
	for _, m := range idx.Manifests {
		distinct[m.Digest] = int64(len(m.Data))
	}
	for _, b := range idx.Blobs {
		if b.MediaType != MediaTypePluginBinary && int64(len(b.Data)) > l.BlobBytes {
			return fmt.Errorf("a plugin config blob (%s) is %d bytes; the hub accepts at most %d bytes for one (is the evaluates list far larger than a catalog's requirements?)", b.Digest, len(b.Data), l.BlobBytes)
		}
		if b.MediaType == MediaTypePluginBinary && l.BinaryBytes > 0 && int64(len(b.Data)) > l.BinaryBytes {
			return fmt.Errorf("a plugin binary (%s) is %d bytes; the installer refuses a binary over %d bytes, so it could be published but not installed", b.Digest, len(b.Data), l.BinaryBytes)
		}
		distinct[b.Digest] = int64(len(b.Data))
	}

	if len(distinct) > l.VersionBlobs {
		return fmt.Errorf("this plugin version has %d distinct blobs (child manifests, configs and binaries, each counted once); the hub accepts at most %d", len(distinct), l.VersionBlobs)
	}
	var total int64
	for _, size := range distinct {
		total += size
	}
	if total > l.VersionBytes {
		return fmt.Errorf("this plugin version is %d bytes in all (every distinct blob counted once, binaries included); the hub accepts at most %d bytes", total, l.VersionBytes)
	}
	return nil
}
