package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
)

func TestWorkBuddyMagpieHandoff(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("PIGEON_ADDR", "127.0.0.1:39545")
	t.Setenv("WORKBUDDY_CONFIG_DIR", "")
	a := workbuddyAI(home)
	original := []byte(`{"models":[{"id":"mine","vendor":"custom","apiKey":"fixtureKey","url":"http://localhost:3425/v1/chat/completions","custom":{"keep":true}},{"id":"old","vendor":"magpie","apiKey":"magpie-workbuddy-ai","url":"http://127.0.0.1:3425/v1/chat/completions"}],"availableModels":["mine","old"],"extra":7}`)
	write := func(path string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	write(a.Path, original)
	cn := workbuddy(home).Path
	write(cn, []byte(`[{"id":"cn","vendor":"local"}]`))
	if a.MagpieHandoff() || !a.ManagedByMagpie() {
		t.Fatal("old Magpie wiring was not recognized with an empty Pigeon catalog")
	}
	var noModels *NoModelsError
	if _, err := a.HandoffMagpie(); !errors.As(err, &noModels) {
		t.Fatalf("handoff without models: %v", err)
	}
	if _, err := os.Stat(a.Path + beforePigeon); !os.IsNotExist(err) {
		t.Fatalf("backup exists for refused handoff: %v", err)
	}
	if err := provider.Save(provider.Provider{ID: "relay", Name: "Relay", Key: "k", Chat: "http://127.0.0.1:1/v1", Models: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	var owned *MagpieOwnershipError
	if err := a.Connect(); !errors.As(err, &owned) || !owned.Handoff || !bytes.Equal(read(a.Path), original) {
		t.Fatalf("ordinary connect modified old Magpie wiring: %v", err)
	}
	// A prior handoff's backup is retained under its original name.
	backup := a.Path + beforePigeon
	write(backup, []byte("earlier backup"))
	if c, err := a.HandoffMagpie(); err != nil || c.How != "magpie" || !a.Wired() || a.ManagedByMagpie() || a.MagpieHandoff() {
		t.Fatalf("handoff: %+v, %v", c, err)
	}
	if c, err := a.HandoffMagpie(); err != nil || c.How != "kept" {
		t.Fatalf("duplicate handoff: %+v, %v", c, err)
	}
	backups, err := filepath.Glob(backup + "-*")
	if err != nil || len(backups) != 1 || !bytes.Equal(read(backups[0]), original) || string(read(backup)) != "earlier backup" {
		t.Fatalf("handoff snapshots: %v, %v", backups, err)
	}
	if string(read(cn)) != `[{"id":"cn","vendor":"local"}]` {
		t.Fatal("handoff changed the other WorkBuddy build")
	}
	var d struct {
		Models    []map[string]any `json:"models"`
		Available []string         `json:"availableModels"`
		Extra     int              `json:"extra"`
	}
	if err := json.Unmarshal(read(a.Path), &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Models) != 2 || d.Models[0]["id"] != "mine" || d.Models[0]["custom"] == nil || d.Models[1]["id"] != "relay/m1" ||
		d.Models[1]["vendor"] != "pigeon" || d.Models[1]["apiKey"] != "magpie" ||
		d.Models[1]["url"] != gateway.URL()+"/agent/workbuddy-ai/v1/chat/completions" || d.Extra != 7 || strings.Join(d.Available, ",") != "mine,relay/m1" {
		t.Fatalf("handoff did not replace just the Magpie model: %+v", d)
	}
	// WorkBuddy's own model editor can change vendor and encrypt the key.
	d.Models[1]["vendor"] = "Custom"
	d.Models[1]["apiKey"] = map[string]any{"$wbEncrypted": 1, "envelope": "fixture", "scheme": "asym-v1"}
	d.Models[1]["disabled"] = true
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	write(a.Path, b)
	if err := a.Sync(); err != nil || !a.Wired() {
		t.Fatalf("edited Pigeon entry was lost on sync: %v", err)
	}
	if err := json.Unmarshal(read(a.Path), &d); err != nil || len(d.Models) != 2 || d.Models[1]["vendor"] != "pigeon" || d.Models[1]["disabled"] != true {
		t.Fatalf("sync did not preserve the edited model: %+v, %v", d, err)
	}
	if err := a.Disconnect(); err != nil || a.Wired() || a.ManagedByMagpie() {
		t.Fatalf("disconnect: %v", err)
	}
	if err := json.Unmarshal(read(a.Path), &d); err != nil || len(d.Models) != 1 || d.Models[0]["id"] != "mine" || strings.Join(d.Available, ",") != "mine" {
		t.Fatalf("disconnect did not preserve native entries: %+v, %v", d, err)
	}
	if !bytes.Equal(read(backups[0]), original) {
		t.Fatal("disconnect removed the original configuration snapshot")
	}
}

func TestWorkBuddyMagpieHandoffKeepsOtherGateways(t *testing.T) {
	a := workbuddyAI(t.TempDir())
	if err := os.MkdirAll(a.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, route := range map[string]string{
		"NAS":   "http://192.168.1.20:3425/v1/chat/completions",
		"relay": "http://127.0.0.1:18088/relay/http://127.0.0.1:3425/v1/chat/completions",
	} {
		t.Run(name, func(t *testing.T) {
			original := []byte(`[{"id":"model","vendor":"magpie","apiKey":"magpie-workbuddy-ai","url":"` + route + `"}]`)
			if err := os.WriteFile(a.Path, original, 0o600); err != nil {
				t.Fatal(err)
			}
			if !a.ManagedByMagpie() || a.MagpieHandoff() || a.Wired() {
				t.Fatal("original route was not kept under Magpie ownership")
			}
			var refused *MagpieHandoffError
			if _, err := a.HandoffMagpie(); !errors.As(err, &refused) {
				t.Fatalf("handoff of Magpie route: %v", err)
			}
			if b, err := os.ReadFile(a.Path); err != nil || !bytes.Equal(b, original) {
				t.Fatalf("refused handoff changed the file: %v", err)
			}
		})
	}
}
