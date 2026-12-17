package verify

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// These checks run before the cryptography, so they need no trusted root: what
// is not a bundle, a cancelled caller and a malformed digest are refused first.

func TestVerifySignature_EmptyBundleIsUnsigned(t *testing.T) {
	for _, bundle := range [][]byte{nil, {}} {
		if _, err := (&Verifier{}).verifySignature(context.Background(), bundle, "sha256:"+strings.Repeat("a", 64)); !errors.Is(err, ErrUnsigned) {
			t.Errorf("verifySignature(%q) = %v, want ErrUnsigned", bundle, err)
		}
	}
}

func TestVerifySignature_BundleThatDoesNotParseIsInvalid(t *testing.T) {
	_, err := (&Verifier{}).verifySignature(context.Background(), []byte(`{"mediaType": 7}`), "sha256:"+strings.Repeat("a", 64))
	if !errors.Is(err, ErrSignatureInvalid) || !strings.Contains(err.Error(), "parse signature bundle") {
		t.Fatalf("verifySignature = %v, want ErrSignatureInvalid naming the parse", err)
	}
}

// A caller that has given up is not made to wait for a verification.
func TestVerifyEntity_CancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := (&Verifier{}).verifyEntity(ctx, nil, "sha256:"+strings.Repeat("a", 64)); !errors.Is(err, context.Canceled) {
		t.Fatalf("verifyEntity on a cancelled context = %v, want context.Canceled", err)
	}
}

// The digest the signature is checked against must be a sha256 of the right
// length, as hex.
func TestVerifyEntity_MalformedIndexDigest(t *testing.T) {
	for name, digest := range map[string]string{
		"empty":            "",
		"not hex":          "sha256:" + strings.Repeat("z", 64),
		"too short":        "sha256:abcd",
		"too long":         "sha256:" + strings.Repeat("a", 66),
		"no algorithm yet": strings.Repeat("a", 10),
	} {
		_, err := (&Verifier{}).verifyEntity(context.Background(), nil, digest)
		if !errors.Is(err, ErrSignatureInvalid) || !strings.Contains(err.Error(), "invalid index digest") {
			t.Errorf("%s: verifyEntity(%q) = %v, want ErrSignatureInvalid naming the digest", name, digest, err)
		}
	}
}
