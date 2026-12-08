package gateway

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/provider"
)

var errAICodexRoute = errors.New("AICodex Gateway requires an explicitly allowed model and a local managed gateway key")

// aicodexLocalKey is set by identifyCaller only after checking a real secret.
// Each Responses WebSocket turn passes through identifyCaller again.
type aicodexLocalKey struct{}

// scopedAgentCaller marks a successful check of an Agent-specific key,
// including its loopback address, owner and endpoint.
type scopedAgentCaller struct{}

// aicodexHistory prevents a local continuation from taking enterprise
// history to another account, endpoint, model, or ordinary provider.
// An unavailable route keeps a separate scope from an ordinary route.
func aicodexHistory(ref string) string {
	ref = unprefixed(ref)
	if !provider.IsAICodexGatewayRef(ref) {
		return ""
	}
	if p, model, ok := provider.Resolve(ref); ok && p.AICodexModelAuthorized(model) {
		if scope := aicodexHistoryFor(p, model); scope != "" {
			return scope
		}
	}
	return ref + "\x00unavailable"
}

func aicodexHistoryFor(p provider.Provider, model string) string {
	if session := p.AICodexHistoryScope(); session != "" {
		return p.ID + "/" + p.OwnModelID(model) + "\x00" + session
	}
	return ""
}

// aicodexSocketHistory resolves aliases under the actual caller key before
// an in-memory WebSocket continuation reads that caller's earlier items.
func aicodexSocketHistory(r *http.Request, ref string) string {
	for _, k := range callerKeys(r) {
		if !access.Named(k) {
			continue
		}
		if who, err := access.Check(k); err == nil {
			if target, ok := who.AliasFor(ref); ok {
				ref = target
			}
			break
		}
	}
	return aicodexHistory(ref)
}

func aicodexSocketMatches(r *http.Request, ref string) bool {
	scope, socket := r.Context().Value(aicodexSocketHistoryKey{}).(string)
	return !socket || scope == aicodexHistory(ref)
}

// aicodexCaller keeps the enterprise grant separate from ordinary gateway
// grants. An unrestricted key, group grant or inferred account grant never
// confers access by itself. The provider prefix must be named explicitly.
func aicodexCaller(r *http.Request, who access.Identity, p provider.Provider, model string) bool {
	return aicodexKeyAllows(r, who, p, model) && p.AICodexModelAuthorized(model)
}

func aicodexKeyAllows(r *http.Request, who access.Identity, p provider.Provider, model string) bool {
	verifiedID, _ := r.Context().Value(aicodexLocalKey{}).(string)
	if verifiedID == "" || verifiedID != who.KeyID || !local(r) || sharedWith(r) || who.Default || who.ReadOnly ||
		who.AccountModels || slices.ContainsFunc(forwardHeaders, func(h string) bool { return r.Header.Get(h) != "" }) {
		return false
	}
	for _, grant := range who.Models {
		id, _, direct := strings.Cut(grant, "/")
		if !direct || !strings.EqualFold(id, p.ID) {
			continue
		}
		if access.ModelAllowed([]string{grant}, p.ID+"/"+model) ||
			access.ModelAllowed([]string{grant}, p.ID+"/"+p.OwnModelID(model)) ||
			access.ModelAllowed([]string{grant}, p.ID+"/"+p.ListedModelID(model)) {
			return true
		}
	}
	return false
}

func aicodexAcceptsInference(r *http.Request, from provider.Protocol) bool {
	switch from {
	case provider.Chat:
		return true
	case provider.Responses:
		return !unaryCompact(r)
	case provider.Anthropic:
		// Accept the local protocol for translation. The upstream signer
		// still permits only the model's advertised Chat or Responses URL.
		return r.URL.Path == "/v1/messages" || r.URL.Path == "/messages"
	}
	return false
}

// countAICodexTokens answers a local estimate. It shares the inference
// entitlement but never asks a vendor to count or selects a stand-in.
func countAICodexTokens(w http.ResponseWriter, r *http.Request, ref string, body []byte) bool {
	explicit := provider.IsAICodexGatewayRef(ref)
	scoped, _ := r.Context().Value(scopedAgentCaller{}).(bool)
	if !explicit && !scoped {
		return false
	}
	p, model, ok := provider.Resolve(ref)
	if !explicit || !ok || !aicodexCaller(r, access.Caller(r.Context()), p, model) {
		writeError(w, provider.Anthropic, http.StatusForbidden, errAICodexRoute.Error())
		return true
	}
	if refuseOff(w, r, provider.Anthropic, ref) {
		return true
	}
	body = withModelSystem(r, p, model, provider.Anthropic, body)
	parsed, err := parseAnthropic(body)
	if err != nil {
		writeError(w, provider.Anthropic, http.StatusBadRequest, err.Error())
		return true
	}
	writeJSON(w, http.StatusOK, map[string]any{"input_tokens": estimate(parsed)})
	return true
}

// aicodexListed applies the enterprise grant before the normal catalog's
// unrestricted-key fast path. Mixed groups aren't an enterprise selection.
func aicodexListed(r *http.Request, who access.Identity, es []provider.Entry) []provider.Entry {
	var find func(string) (provider.Group, []provider.Member, bool)
	drop := func(e provider.Entry) bool {
		if e.Group != "" {
			if find == nil {
				find = provider.GroupFinder()
			}
			g, ms, ok := find(e.ID)
			return ok && g.HasAICodexMembers(ms)
		}
		return e.Provider != nil && e.Provider.IsAICodexGateway() && !aicodexCaller(r, who, *e.Provider, e.Model)
	}
	for i, e := range es {
		if drop(e) {
			out := slices.Clone(es)
			return append(out[:i], slices.DeleteFunc(out[i+1:], drop)...)
		}
	}
	return es
}

type aicodexRouteKey struct{}
type aicodexAskedKey struct{}
type aicodexSocketHistoryKey struct{}
type aicodexAuxiliaryKey struct{}

type aicodexRoute struct {
	providerID, model, history string
}

type aicodexAsked struct {
	model, history string
}

// aicodexSignContext accepts only the direct model route admitted by serve.
// Other callers of forwardOnce, including auxiliary models and stand-ins,
// cannot use the credentials.
func aicodexSignContext(ctx context.Context, p provider.Provider, to provider.Protocol, path string) (context.Context, error) {
	if auxiliary, _ := ctx.Value(aicodexAuxiliaryKey{}).(bool); auxiliary {
		return ctx, errAICodexRoute
	}
	route, _ := ctx.Value(aicodexRouteKey{}).(aicodexRoute)
	if !p.IsAICodexGateway() {
		if route.providerID != "" {
			return ctx, errAICodexRoute
		}
		return ctx, nil
	}
	if route.providerID != p.ID || route.history != aicodexHistoryFor(p, route.model) || !p.AICodexModelAuthorized(route.model) ||
		!(to == provider.Responses && path == "/responses" || to == provider.Chat && path == "/chat/completions") {
		return ctx, errAICodexRoute
	}
	return provider.WithAICodexInference(ctx, p.ID, route.model), nil
}
