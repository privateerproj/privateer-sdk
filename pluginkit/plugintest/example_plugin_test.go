package plugintest_test

// This file is a small plugin, laid out like one pvtr generate-plugin makes,
// and the test its author would write for it. The plugin's own code lives in
// data, evaluation_plans and reusable_steps; here it is inline.

import (
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/gemaraproj/go-gemara"

	"github.com/privateerproj/privateer-sdk/pluginkit/plugintest"
)

// Payload is what the plugin's loader would return (data.Payload).
type Payload struct {
	TrustedKeys []string
	Buckets     []Bucket
}

// Bucket is what the loader learns about one bucket.
type Bucket struct {
	Name        string
	KeyID       string
	RecoverDays int
	Owner       string
}

// TypedStep is the step signature a generated plugin declares.
type TypedStep func(Payload) (gemara.Result, string, gemara.ConfidenceLevel)

// BucketsUseTrustedKeys fails when a bucket is encrypted with a key the
// organization does not trust.
func BucketsUseTrustedKeys(p Payload) (gemara.Result, string, gemara.ConfidenceLevel) {
	if len(p.Buckets) == 0 {
		return gemara.Unknown, "no buckets were loaded", gemara.Low
	}
	for _, b := range p.Buckets {
		if !slices.Contains(p.TrustedKeys, b.KeyID) {
			return gemara.Failed, fmt.Sprintf("bucket %s uses untrusted key %q", b.Name, b.KeyID), gemara.High
		}
	}
	return gemara.Passed, "every bucket uses a trusted key", gemara.High
}

// BucketsAreEncrypted fails when a bucket has no key.
func BucketsAreEncrypted(p Payload) (gemara.Result, string, gemara.ConfidenceLevel) {
	if len(p.Buckets) == 0 {
		return gemara.Unknown, "no buckets were loaded", gemara.Low
	}
	for _, b := range p.Buckets {
		if b.KeyID == "" {
			return gemara.Failed, fmt.Sprintf("bucket %s is not encrypted", b.Name), gemara.High
		}
	}
	return gemara.Passed, "every bucket is encrypted", gemara.High
}

// BucketsAreRecoverable fails when a deleted bucket is kept for less than 7 days.
func BucketsAreRecoverable(p Payload) (gemara.Result, string, gemara.ConfidenceLevel) {
	if len(p.Buckets) == 0 {
		return gemara.Unknown, "no buckets were loaded", gemara.Low
	}
	for _, b := range p.Buckets {
		if b.RecoverDays < 7 {
			return gemara.Failed, fmt.Sprintf("bucket %s is recoverable for %d days", b.Name, b.RecoverDays), gemara.High
		}
	}
	return gemara.Passed, "every bucket is recoverable for 7 days or more", gemara.High
}

// BucketOwnersAreKnown asks for review when a bucket has no owner.
func BucketOwnersAreKnown(p Payload) (gemara.Result, string, gemara.ConfidenceLevel) {
	for _, b := range p.Buckets {
		if b.Owner == "" {
			return gemara.NeedsReview, fmt.Sprintf("bucket %s has no owner", b.Name), gemara.Medium
		}
	}
	return gemara.Passed, "every bucket has an owner", gemara.Medium
}

// Suite_EXAMPLE_Storage maps each requirement to its steps
// (evaluation_plans.Suite_<catalog>).
var Suite_EXAMPLE_Storage = map[string][]TypedStep{
	"EXAMPLE.Storage.C01.TR01": {BucketsUseTrustedKeys},
	"EXAMPLE.Storage.C01.TR02": {BucketsAreEncrypted},
	"EXAMPLE.Storage.C02.TR01": {BucketsAreRecoverable},
	"EXAMPLE.Storage.C02.TR02": {BucketOwnersAreKnown},
}

// catalogs points at the catalogs the plugin embeds. A generated plugin
// passes its embed.FS and data directory from package main instead.
var catalogs = plugintest.Catalogs{FS: os.DirFS("testdata"), Dir: "catalogs"}

// TestExamplePlugin is the test a plugin author writes: one step called
// directly, then the whole catalog against a payload with one bad bucket.
func TestExamplePlugin(t *testing.T) {
	t.Run("one step", func(t *testing.T) {
		result, message, _ := BucketsAreEncrypted(Payload{Buckets: []Bucket{{Name: "logs"}}})
		if result != gemara.Failed {
			t.Errorf("BucketsAreEncrypted = %v %q, want Failed", result, message)
		}
	})

	t.Run("whole catalog", func(t *testing.T) {
		payload := Payload{
			TrustedKeys: []string{"key-1"},
			Buckets: []Bucket{
				{Name: "logs", KeyID: "key-1", RecoverDays: 30, Owner: "ops"},
				{Name: "backups", KeyID: "key-9", RecoverDays: 3},
			},
		}
		r := plugintest.RunSuite(t, catalogs, "EXAMPLE.Storage", Suite_EXAMPLE_Storage, payload, plugintest.Options{})

		r.Expect(t, "EXAMPLE.Storage.C01.TR01", gemara.Failed, `untrusted key "key-9"`)
		r.Expect(t, "EXAMPLE.Storage.C01.TR02", gemara.Passed, "")
		r.Expect(t, "EXAMPLE.Storage.C02.TR01", gemara.Failed, "3 days")
		r.Expect(t, "EXAMPLE.Storage.C02.TR02", gemara.NeedsReview, "backups has no owner")
		if r.Result() != gemara.Failed {
			t.Errorf("catalog result = %v, want Failed", r.Result())
		}
		r.Golden(t, "testdata/example_plugin.golden")
	})
}
