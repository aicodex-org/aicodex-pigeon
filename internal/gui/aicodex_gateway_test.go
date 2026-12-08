package gui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A shared browser page must not start or read an OAuth session whose
// callback runs on the desktop host.
func TestAICodexGatewaySignInIsDesktopOnly(t *testing.T) {
	for _, w := range []Windows{webHost{}, appWebHost{}} {
		mux := http.NewServeMux()
		aicodexGatewayRoutes(mux, w)
		for _, route := range []struct{ method, path string }{
			{"POST", "/api/aicodex-gateway/signin"},
			{"GET", "/api/aicodex-gateway/signin/attempt"},
			{"POST", "/api/aicodex-gateway/signin/attempt/cancel"},
			{"POST", "/api/aicodex-gateway/enable"},
			{"POST", "/api/aicodex-gateway/refresh"},
			{"POST", "/api/aicodex-gateway/signout"},
			{"POST", "/api/aicodex-gateway/remove"},
			{"GET", "/api/agents/enterprise/workbuddy-ai"},
			{"POST", "/api/agents/enterprise/workbuddy-ai"},
		} {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(route.method, route.path, strings.NewReader("{}")))
			if rec.Code != http.StatusNotFound {
				t.Errorf("%T %s %s: status %d, want 404", w, route.method, route.path, rec.Code)
			}
		}
	}
}

// The ordinary API-key editor cannot overwrite the official account
// provider or silently reinterpret a save as a credential change.
func TestAICodexGatewayGenericEditorRejectsReservedID(t *testing.T) {
	mux := http.NewServeMux()
	providerRoutes(mux, nil)
	for _, body := range []string{
		`{"id":"AICODEX-GATEWAY","chat":"https://unrelated.example/v1","key":"synthetic-key"}`,
		`{"id":"renamed","from":"aicodex-gateway","chat":"https://unrelated.example/v1"}`,
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", "/api/provider/save", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "AICodex Gateway card") {
			t.Errorf("save: status %d, body %s", rec.Code, rec.Body.String())
		}
	}
}

func TestAICodexGatewayBulkRemovalRequiresItsCard(t *testing.T) {
	mux := http.NewServeMux()
	providerRoutes(mux, nil)
	r := httptest.NewRequest("POST", "/api/providers/delete", strings.NewReader(`{"ids":["aicodex-gateway"]}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "AICodex Gateway card") {
		t.Errorf("bulk remove: status %d, body %s", rec.Code, rec.Body.String())
	}
}
