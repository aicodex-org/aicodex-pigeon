package provider

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/probelog"
)

type aicodexKeyProbeContext struct{}

// An editor test uses its draft key and model directory without replacing
// the entitlement list used to authorize running Agent requests.
func (p Provider) testAICodexKey(ctx context.Context, models []string) []Result {
	ctx = p.ownRequests(p.Via(ctx), probelog.KindTest)
	listed, err := p.listAICodexDraft(ctx)
	if err != nil {
		if len(models) == 0 {
			return []Result{{Error: err.Error()}}
		}
		out := make([]Result, 0, len(models))
		for _, model := range models {
			out = append(out, Result{Model: model, Error: err.Error()})
		}
		return out
	}
	try := func(proto Protocol, model string) Result {
		if model == "" || proto == "" {
			return Result{Protocol: proto, Model: model, Error: "No authorized AICodex Gateway model is listed for this endpoint"}
		}
		if pat, off := ModelDisabled(p.ID, model); off {
			return Result{Protocol: proto, Model: model, Error: "model is disabled by " + pat}
		}
		return p.testOn(context.WithValue(ctx, aicodexKeyProbeContext{}, true), testClient(ctx), proto, model, p.OwnModelID(model))
	}
	protocols := p.Speaks()
	if client := testClient(ctx); client != "" {
		protocols = []Protocol{clientProto(client, protocols)}
	}
	if len(models) == 0 {
		out := make([]Result, 0, len(protocols))
		for _, proto := range protocols {
			var model string
			for _, m := range p.ExposedOf(listed) {
				if slices.Contains(m.APIs, string(proto)) {
					model = m.ID
					break
				}
			}
			out = append(out, try(proto, model))
		}
		return out
	}
	out := make([]Result, 0, len(models))
	for _, model := range models {
		var proto Protocol
		if i := slices.IndexFunc(listed, func(m catalog.Model) bool { return m.ID == p.OwnModelID(model) }); i >= 0 {
			for _, api := range protocols {
				if slices.Contains(listed[i].APIs, string(api)) {
					proto = api
					break
				}
			}
		}
		out = append(out, try(proto, model))
	}
	return out
}

func (p Provider) signAICodexKeyProbe(req *http.Request, proto Protocol) error {
	server, _, ok := p.aicodexCatalogIdentity()
	path := aicodexInferencePath(proto)
	if !ok || p.ID != AICodexGatewayKeyID || req.Method != http.MethodPost ||
		path == "" || req.URL.String() != server+path {
		return errors.New("AICodex Gateway test does not match the configured endpoint")
	}
	req.Header.Set("Authorization", "Bearer "+p.Key)
	return nil
}
