package gui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/agent"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
)

func TestWorkBuddyMagpieHandoffAPI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("PIGEON_ADDR", "127.0.0.1:39545")
	path := filepath.Join(home, ".workbuddy-ai", "models.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	original := `[{"id":"old","vendor":"magpie","apiKey":"magpie-workbuddy-ai","url":"http://127.0.0.1:3425/v1/chat/completions"}]`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := provider.Save(provider.Provider{ID: "demo", Name: "Demo", Key: "fixture", Chat: "http://127.0.0.1:1/v1", Models: []string{"test"}}); err != nil {
		t.Fatal(err)
	}
	h := Handler(nil, nil)
	post := func(action string) *httptest.ResponseRecorder {
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest("POST", "/api/agents/"+action+"/workbuddy-ai", strings.NewReader("{}")))
		return r
	}
	r := post("connect")
	var refusal map[string]string
	if err := json.Unmarshal(r.Body.Bytes(), &refusal); err != nil {
		t.Fatal(err)
	}
	if r.Code != http.StatusBadRequest || refusal["code"] != "magpie_owned" || refusal["magpieHandoff"] != "true" ||
		refusal["agent"] != "WorkBuddy AI" || refusal["said"] != agent.MagpieOwnershipSaid {
		t.Fatalf("ordinary connect response: %d %s", r.Code, r.Body)
	}
	r = post("handoff")
	var got struct{ Connected *agent.Connection }
	if err := json.Unmarshal(r.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if r.Code != http.StatusOK || got.Connected == nil || got.Connected.How != "magpie" {
		t.Fatalf("handoff response: %d %s", r.Code, r.Body)
	}
	if b, err := os.ReadFile(path + ".before-pigeon"); err != nil || string(b) != original {
		t.Fatalf("handoff did not save original: %v", err)
	}
	if b, err := os.ReadFile(path); err != nil || !strings.Contains(string(b), gateway.URL()+"/agent/workbuddy-ai/v1/chat/completions") {
		t.Fatalf("handoff did not write Pigeon's route: %v", err)
	}
}
