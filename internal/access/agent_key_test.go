package access

import (
	"errors"
	"slices"
	"testing"
)

func TestAgentKeyScopeAndLifecycle(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const owner = "workbuddy-ai"
	const firstModel = "aicodex-gateway/model-a"
	const secondModel = "aicodex-gateway/model-b"
	var firstSecret, attemptedSecret string
	if err := EnsureAgentKey(owner, []string{firstModel}, func(secret string) error {
		firstSecret = secret
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	first, err := AgentKey(owner)
	if err != nil || first.Secret != firstSecret || first.ID == "" {
		t.Fatalf("Agent credential was not persisted: %v", err)
	}
	if keys, err := Export(); err != nil || len(keys) != 0 {
		t.Fatalf("Agent credential is in the regular gateway export: %v", err)
	}
	if _, ok := Authenticate(firstSecret); ok {
		t.Fatal("Agent credential was accepted as an ordinary gateway key")
	}
	if owner, who, err := CheckAgentKey(firstSecret); err != nil || owner != first.Agent || who.Default || who.Admin != "" || !slices.Equal(who.MCP, []string{NoMCP}) || !slices.Equal(who.Models, []string{firstModel}) {
		t.Fatal("Agent credential did not retain only its exact grants")
	}

	if err := EnsureAgentKey(owner, []string{firstModel, firstModel}, func(secret string) error {
		if secret != firstSecret {
			t.Error("equivalent enrollment rotated the key")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	writeErr := errors.New("configuration write failed")
	if err := EnsureAgentKey(owner, []string{secondModel}, func(secret string) error {
		attemptedSecret = secret
		if secret == firstSecret {
			t.Error("changing scope reused the old credential")
		}
		if _, _, err := CheckAgentKey(firstSecret); err == nil {
			t.Error("original credential stayed active with a pending change")
		}
		return writeErr
	}); !errors.Is(err, writeErr) {
		t.Fatalf("got %v, want the config write error", err)
	}
	if _, _, err := CheckAgentKey(attemptedSecret); err == nil {
		t.Fatal("key from a failed config write is still active")
	}
	if _, who, err := CheckAgentKey(firstSecret); err != nil || !slices.Equal(who.Models, []string{firstModel}) {
		t.Fatal("previous key was not restored after failed config write")
	}
	if err := DeleteAgentKey(owner); err != nil {
		t.Fatal(err)
	}
	if _, _, err := CheckAgentKey(firstSecret); err == nil {
		t.Fatal("revoked Agent key was still active")
	}
}

func TestAgentKeyRejectsAmbiguousGrants(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for _, ref := range []string{"", "ordinary/model", "aicodex-gateway/*", "re:aicodex-gateway/.*", "aicodex-gateway/model\n"} {
		if err := EnsureAgentKey("workbuddy-ai", []string{ref}, func(string) error {
			t.Error("config writer called on rejected scope")
			return nil
		}); err == nil {
			t.Errorf("accepted %q as an exact enterprise model grant", ref)
		}
	}
}
