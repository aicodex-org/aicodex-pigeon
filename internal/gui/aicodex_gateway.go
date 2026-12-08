package gui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/yetone/magpie/internal/agent"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

type aicodexBrokerWindowHost interface {
	OpenAICodexBrokerWindow(ctx context.Context, id, startURL, callbackURL string, onCallback func(string), onClose func()) error
	CloseAICodexBrokerWindow(id string)
}

type aicodexSignInOpened struct {
	signInOpened
	NativeWindow bool `json:"nativeWindow,omitempty"`
}

// aicodexGatewayRoutes keeps the local browser flow and settings on the
// desktop that receives the OAuth callback.
func aicodexGatewayRoutes(mux *http.ServeMux, w Windows) {
	desktop := func(handler http.HandlerFunc) http.HandlerFunc {
		return func(rw http.ResponseWriter, r *http.Request) {
			if isWeb(w) {
				http.NotFound(rw, r)
				return
			}
			rw.Header().Set("Cache-Control", "no-store")
			handler(rw, r)
		}
	}
	mux.HandleFunc("GET /api/agents/enterprise/{id}", desktop(showEnterpriseAgent))
	mux.HandleFunc("POST /api/agents/enterprise/{id}", desktop(connectEnterpriseAgent))
	mux.HandleFunc("POST /api/aicodex-gateway/signin", desktop(func(rw http.ResponseWriter, r *http.Request) {
		var in struct{ Server string }
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&in); err != nil {
			fail(rw, err)
			return
		}
		if err := provider.ConfigureAICodexGateway(in.Server); err != nil {
			fail(rw, err)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		linkOnly := settings.Shared().SignInLinkOnly
		if window, ok := w.(aicodexBrokerWindowHost); ok && !linkOnly {
			attempt, err := provider.StartAICodexBrokerSignIn(ctx, in.Server)
			if err != nil {
				fail(rw, err)
				return
			}
			// Give the card a cancellable ID while the native view starts.
			st := attempt.SignInState
			st.URL = ""
			writeJSON(rw, aicodexSignInOpened{signInOpened: signInOpened{SignInState: st}, NativeWindow: true})
			go openAICodexBrokerWindow(window, attempt)
			return
		}
		st, err := provider.StartAICodexSignIn(ctx, in.Server)
		if err != nil {
			fail(rw, err)
			return
		}
		// The card opens the browser after confirming it still owns this
		// attempt. A canceled request can finish preparing a login later.
		writeJSON(rw, signInOpened{SignInState: st, LinkOnly: linkOnly})
	}))
	mux.HandleFunc("GET /api/aicodex-gateway/signin/{id}", desktop(func(rw http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		st, ok := provider.AICodexSignInStatus(id)
		if !ok {
			http.NotFound(rw, r)
			return
		}
		writeJSON(rw, map[string]string{"state": st.State, "error": st.Error})
	}))
	mux.HandleFunc("POST /api/aicodex-gateway/signin/{id}/cancel", desktop(func(rw http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		provider.CancelAICodexSignIn(id)
		rw.WriteHeader(http.StatusNoContent)
	}))
	mux.HandleFunc("POST /api/aicodex-gateway/{action}", desktop(changeAICodexGateway))
}

func openAICodexBrokerWindow(window aicodexBrokerWindowHost, attempt provider.AICodexBrokerAttempt) {
	// WebView2 may need time to launch a cold profile. The startup limit
	// applies to the window while the attempt owns its entire lifetime.
	ctx, cancel := context.WithTimeout(attempt.Context, 45*time.Second)
	defer cancel()
	if ctx.Err() != nil {
		return
	}
	err := window.OpenAICodexBrokerWindow(ctx, attempt.ID, attempt.URL, attempt.CallbackURL, attempt.Complete, attempt.Cancel)
	if err != nil {
		message := err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			message = "The AICodex gateway sign-in window took too long to open."
		}
		attempt.Fail(message)
		return
	}
	context.AfterFunc(attempt.Context, func() { window.CloseAICodexBrokerWindow(attempt.ID) })
}

func showEnterpriseAgent(rw http.ResponseWriter, r *http.Request) {
	a, setup, err := enterpriseAgent(r)
	if err != nil {
		fail(rw, err)
		return
	}
	models, selected := setup.models(), setup.selected()
	if len(models) == 0 && len(selected) == 0 {
		fail(rw, &agent.UnavailableModelsError{Said: "No AICodex Gateway models are available for this Agent."})
		return
	}
	handoff := setup.handoff && a.ManagedByMagpie()
	if a.ManagedByMagpie() && !setup.beside && !handoff && len(selected) == 0 {
		fail(rw, &agent.MagpieOwnershipError{Agent: a.Name})
		return
	}
	type choice struct {
		Ref   string `json:"ref"`
		Label string `json:"label"`
	}
	choices := make([]choice, 0, len(models))
	for _, model := range models {
		choices = append(choices, choice{model.Ref, model.Label})
	}
	writeJSON(rw, struct {
		Models   []choice `json:"models"`
		Selected []string `json:"selected,omitempty"`
		Handoff  bool     `json:"handoff"`
		Single   bool     `json:"single,omitempty"`
		Beside   bool     `json:"beside,omitempty"`
	}{choices, selected, handoff, setup.single, setup.beside})
}

func connectEnterpriseAgent(rw http.ResponseWriter, r *http.Request) {
	a, setup, err := enterpriseAgent(r)
	if err != nil {
		fail(rw, err)
		return
	}
	var in struct {
		Models     []string `json:"models"`
		Handoff    bool     `json:"handoff"`
		Disconnect bool     `json:"disconnect"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(rw, r.Body, 64<<10)).Decode(&in); err != nil {
		fail(rw, err)
		return
	}
	if in.Disconnect {
		if !setup.beside || len(in.Models) != 0 || in.Handoff || len(setup.selected()) == 0 {
			fail(rw, errors.New("No enterprise models are connected to this Agent."))
			return
		}
		if err := setup.disconnect(); err != nil {
			fail(rw, err)
			return
		}
		s := state()
		s.Connected = &agent.Connection{How: "enterprise-disconnected"}
		writeJSON(rw, s)
		return
	}
	if !setup.beside && a.ManagedByMagpie() && !(setup.handoff && in.Handoff) {
		fail(rw, &agent.MagpieOwnershipError{Agent: a.Name})
		return
	}
	var linked agent.Linked
	if !setup.beside {
		linked = agent.LinkedOf(a)
	}
	c, err := setup.connect(in.Models, in.Handoff)
	if err != nil {
		fail(rw, err)
		return
	}
	if !setup.beside {
		resumeOnWire(a)
	}
	s := state()
	if !setup.beside && a.Notice != nil {
		s.Notice = a.Notice()
	}
	if !setup.beside {
		withLinked(&s, linked)
	}
	c.How = "enterprise"
	s.Connected = &c
	writeJSON(rw, s)
}

type enterpriseAgentSetup struct {
	models     func() []agent.Option
	selected   func() []string
	connect    func([]string, bool) (agent.Connection, error)
	disconnect func() error
	single     bool
	beside     bool
	handoff    bool
	launch     string
}

func enterpriseSetup(a *agent.Agent) enterpriseAgentSetup {
	connect := func(apply func([]string) (agent.Connection, error)) func([]string, bool) (agent.Connection, error) {
		return func(models []string, _ bool) (agent.Connection, error) { return apply(models) }
	}
	switch a.ID {
	case "claude", "cc-haha":
		return enterpriseAgentSetup{models: a.ClaudeEnterpriseModels, selected: a.ClaudeEnterpriseSelection,
			connect: connect(a.ConnectClaudeEnterprise), disconnect: a.DisconnectClaudeEnterprise, single: true}
	case "codex":
		return enterpriseAgentSetup{models: a.CodexEnterpriseModels, selected: a.CodexEnterpriseSelection,
			connect: connect(a.ConnectCodexEnterprise), disconnect: a.DisconnectCodexEnterprise, beside: true, launch: agent.CodexEnterpriseLaunch}
	case "deveco":
		return enterpriseAgentSetup{models: a.DevEcoEnterpriseModels, selected: a.DevEcoEnterpriseSelection,
			connect: connect(a.ConnectDevEcoEnterprise), disconnect: a.DisconnectDevEcoEnterprise, beside: true}
	case "workbuddy", "workbuddy-ai":
		return enterpriseAgentSetup{models: a.WorkBuddyEnterpriseModels, selected: a.WorkBuddyEnterpriseSelection,
			connect: a.ConnectWorkBuddyEnterprise, disconnect: a.Disconnect, handoff: a.WorkBuddyEnterpriseHandoff()}
	}
	return enterpriseAgentSetup{}
}

func enterpriseAgent(r *http.Request) (*agent.Agent, enterpriseAgentSetup, error) {
	a, err := agent.Find(r.PathValue("id"))
	if err != nil {
		return nil, enterpriseAgentSetup{}, err
	}
	setup := enterpriseSetup(a)
	if setup.models == nil {
		return nil, setup, &agent.UnavailableModelsError{Said: "No AICodex Gateway models are available for this Agent."}
	}
	return a, setup, nil
}

// changeAICodexGateway applies only the account actions exposed by its
// card. Model selections stay bound to the enterprise provider.
func changeAICodexGateway(rw http.ResponseWriter, r *http.Request) {
	var err error
	switch r.PathValue("action") {
	case "enable":
		var in struct{ Enabled *bool }
		if err = json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&in); err == nil {
			if in.Enabled == nil {
				err = errors.New("enabled must be true or false")
			} else {
				err = provider.SetAICodexGatewayEnabled(*in.Enabled)
			}
		}
	case "refresh":
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		_, err = provider.RefreshAICodexGateway(ctx)
	case "signout":
		// A later sign-in must explicitly enable its new account before it
		// serves any enterprise requests.
		if provider.GetAICodexGatewayStatus().Configured {
			err = provider.SetAICodexGatewayEnabled(false)
		}
		if err == nil {
			err = provider.AICodexSignOut()
		}
	case "remove":
		err = provider.RemoveAICodexGateway()
	default:
		http.NotFound(rw, r)
		return
	}
	if err != nil {
		fail(rw, err)
		return
	}
	agent.SyncCatalogSoon()
	st := providersState()
	writeJSON(rw, st)
	keepProviders(st)
}
