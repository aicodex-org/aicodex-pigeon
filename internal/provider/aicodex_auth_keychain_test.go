package provider

import (
	"bytes"
	"encoding/base64"
	"path/filepath"
	"testing"
)

func TestAICodexDarwinCredentialOpensLegacyAndLargeSessions(t *testing.T) {
	const account = "fixture-account"
	path := filepath.Join(t.TempDir(), "session")
	legacy := []byte(`{"access":"legacy-fixture"}`)
	if got, err := aicodexOpenDarwinSecret(base64.StdEncoding.EncodeToString(legacy), path, account); err != nil || !bytes.Equal(got, legacy) {
		t.Fatalf("could not open legacy credential: %v", err)
	}
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	value := aicodexSealedKeyPrefix + key
	aead, err := aicodexDarwinCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	large := bytes.Repeat([]byte("long-token-fixture"), 1024)
	sealed := aead.Seal(nil, nil, large, []byte(account))
	if err := writePrivateQuiet(path, sealed); err != nil {
		t.Fatal(err)
	}
	if got, err := aicodexOpenDarwinSecret(value, path, account); err != nil || !bytes.Equal(got, large) {
		t.Fatalf("could not open a large sealed credential: %v", err)
	}
	if _, err := aicodexOpenDarwinSecret(value, path, account+"-other"); err == nil {
		t.Fatal("the sealed credential accepted another profile")
	}
	sealed[len(sealed)-1] ^= 1
	if err := writePrivateQuiet(path, sealed); err != nil {
		t.Fatal(err)
	}
	if _, err := aicodexOpenDarwinSecret(value, path, account); err == nil {
		t.Fatal("the sealed credential accepted modified ciphertext")
	}
}
