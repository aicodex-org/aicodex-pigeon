package gui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

type testAICodexBrokerWindow struct {
	importWindows
	opened chan testAICodexBrokerOpen
	closed chan string
}

type testAICodexBrokerOpen struct {
	start, callback string
	userClose       func()
}

func (w *testAICodexBrokerWindow) OpenAICodexBrokerWindow(ctx context.Context, _, start, callback string, _ func(string), close func()) error {
	select {
	case w.opened <- testAICodexBrokerOpen{start, callback, close}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (w *testAICodexBrokerWindow) CloseAICodexBrokerWindow(id string) { w.closed <- id }

type pendingAICodexBrokerWindow struct {
	testAICodexBrokerWindow
	opening chan string
	fail    chan error
	stopped chan error
}

func (w *pendingAICodexBrokerWindow) OpenAICodexBrokerWindow(ctx context.Context, id, _, _ string, _ func(string), _ func()) error {
	w.opening <- id
	select {
	case err := <-w.fail:
		return err
	case <-ctx.Done():
		w.stopped <- ctx.Err()
		return ctx.Err()
	}
}

func TestAICodexBrokerWindowStartup(t *testing.T) {
	start := func(t *testing.T) (*pendingAICodexBrokerWindow, *http.ServeMux, string) {
		t.Helper()
		sandboxHome(t)
		t.Cleanup(provider.AICodexAuthForTest(&http.Client{}))
		w := &pendingAICodexBrokerWindow{opening: make(chan string, 1), fail: make(chan error, 1), stopped: make(chan error, 1)}
		mux := http.NewServeMux()
		aicodexGatewayRoutes(mux, w)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		r := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/api/aicodex-gateway/signin", strings.NewReader(`{"server":"https://gateway.example.com"}`))
		mux.ServeHTTP(r, request.WithContext(ctx))
		var opened aicodexSignInOpened
		if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &opened) != nil || opened.ID == "" || !opened.NativeWindow {
			t.Fatalf("no attempt ID before the native window started: HTTP %d %s", r.Code, r.Body)
		}
		t.Cleanup(func() { provider.CancelAICodexSignIn(opened.ID) })
		select {
		case id := <-w.opening:
			if id != opened.ID {
				t.Fatal("the window and page did not use the same sign-in attempt")
			}
		case <-ctx.Done():
			t.Fatal("sign-in did not start the native window")
		}
		return w, mux, opened.ID
	}

	t.Run("cancel pending native window", func(t *testing.T) {
		w, mux, id := start(t)
		stopped := httptest.NewRecorder()
		mux.ServeHTTP(stopped, httptest.NewRequest(http.MethodPost, "/api/aicodex-gateway/signin/"+id+"/cancel", nil))
		select {
		case err := <-w.stopped:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("window context ended with %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("cancel left the native window starting")
		}
		st, _ := provider.AICodexSignInStatus(id)
		if stopped.Code != http.StatusNoContent || st.State != "canceled" {
			t.Fatalf("cancel HTTP %d, sign-in state %q", stopped.Code, st.State)
		}
	})

	t.Run("report native startup error on poll", func(t *testing.T) {
		w, mux, id := start(t)
		const message = "native window fixture failed to open"
		w.fail <- errors.New(message)
		pollEnterprise(t, "the native window failure", func() bool {
			r := httptest.NewRecorder()
			mux.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/api/aicodex-gateway/signin/"+id, nil))
			var status struct{ State, Error string }
			return r.Code == http.StatusOK && json.Unmarshal(r.Body.Bytes(), &status) == nil &&
				status.State == "failed" && status.Error == message
		})
	})
}

func TestAICodexDesktopBrokerWhenPigeonDiscoveryIsDisabled(t *testing.T) {
	sandboxHome(t)
	const server = "https://gateway.example.com/tenant"
	const disabled = `{"code":"pigeon_oidc_disabled","message":"信鸽认证配置暂不可用"}`
	var discoveries int
	t.Cleanup(provider.AICodexAuthForTest(&http.Client{Transport: upstreamFake(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != server+"/api/v2/auth/oidc/pigeon/configuration" {
			t.Fatalf("unexpected upstream URL %s", r.URL.Redacted())
		}
		discoveries++
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader(disabled))}, nil
	})}))
	w := &testAICodexBrokerWindow{opened: make(chan testAICodexBrokerOpen, 1), closed: make(chan string, 2)}
	mux := http.NewServeMux()
	aicodexGatewayRoutes(mux, w)
	signIn := func() *httptest.ResponseRecorder {
		r := httptest.NewRecorder()
		mux.ServeHTTP(r, httptest.NewRequest(http.MethodPost, "/api/aicodex-gateway/signin", strings.NewReader(`{"server":"`+server+`"}`)))
		return r
	}
	start := func() (string, testAICodexBrokerOpen) {
		t.Helper()
		r := signIn()
		var result struct {
			ID, URL      string
			NativeWindow bool
		}
		if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &result) != nil || !result.NativeWindow || result.ID == "" || result.URL != "" || discoveries != 0 {
			t.Fatalf("desktop sign-in did not open the broker with Pigeon discovery disabled: HTTP %d %s", r.Code, r.Body)
		}
		var opened testAICodexBrokerOpen
		select {
		case opened = <-w.opened:
		case <-time.After(5 * time.Second):
			t.Fatal("the native window was not opened")
		}
		u, err := url.Parse(opened.start)
		if err != nil || u.Scheme+"://"+u.Host+u.Path != server+"/api/oauth/aicodex-admin/desktop-authorize" ||
			u.Query().Get("state") == "" || opened.callback != server+"/oauth/aicodex-admin" {
			t.Fatal("the window did not receive the tenant's desktop authorization and callback URLs")
		}
		return result.ID, opened
	}
	waitClosed := func(id string) {
		t.Helper()
		select {
		case closed := <-w.closed:
			if closed != id {
				t.Fatal("another attempt's window was closed")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("authorization window remained open without a status poll")
		}
	}
	first, _ := start()
	second, opened := start()
	waitClosed(first)
	opened.userClose()
	waitClosed(second)
	status, _ := provider.AICodexSignInStatus(second)
	if status.State != "canceled" {
		t.Fatalf("closing the native window left login %q", status.State)
	}
	config := settings.Load()
	config.SignInLinkOnly = true
	if err := settings.Save(config); err != nil {
		t.Fatal(err)
	}
	if r := signIn(); discoveries != 1 || r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "sign-in is disabled") {
		t.Fatalf("manual-link preference did not use the separate Pigeon client: HTTP %d %s", r.Code, r.Body)
	}
}
