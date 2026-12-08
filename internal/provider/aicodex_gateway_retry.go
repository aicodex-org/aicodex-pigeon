package provider

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

// doAICodexAccessRequest repeats a rejected request once only when the
// upstream explicitly rejected the OAuth token before serving the model.
// A quota error, permission error, or interrupted stream cannot trigger it.
func (p Provider) doAICodexAccessRequest(client *http.Client, req *http.Request, server, generation string) (*http.Response, error) {
	res, err := client.Do(req)
	if err != nil || p.ID != AICodexGatewayID || res.StatusCode != http.StatusUnauthorized ||
		(req.Body != nil && req.GetBody == nil) || !aicodexExpiredCredential(res) {
		return res, err
	}
	rejected := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
	token, err := aicodexBearerAfter401(req.Context(), server, generation, rejected)
	if err != nil || token == "" || token == rejected {
		return res, nil
	}
	if destination, ok := req.Context().Value(aicodexDestinationKey{}).(aicodexDestination); ok && !p.aicodexInferenceCurrent(destination.model) {
		return res, nil
	}
	retry := req.Clone(req.Context())
	if req.GetBody != nil {
		retry.Body, err = req.GetBody()
		if err != nil {
			return res, nil
		}
	}
	retry.Header.Set("Authorization", "Bearer "+token)
	res.Body.Close()
	return client.Do(retry)
}

type aicodexResponseBody struct {
	io.Reader
	io.Closer
}

// aicodexExpiredCredential peeks at a bounded OpenAI-style error while
// preserving the whole response for the ordinary error path.
func aicodexExpiredCredential(res *http.Response) bool {
	original := res.Body
	prefix, err := io.ReadAll(io.LimitReader(original, 8<<10))
	res.Body = aicodexResponseBody{io.MultiReader(bytes.NewReader(prefix), original), original}
	if err != nil {
		return false
	}
	var envelope struct {
		Code  string `json:"code"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(prefix, &envelope) != nil {
		return false
	}
	for _, code := range []string{envelope.Code, envelope.Error.Code} {
		switch code {
		case "auth_center_access_token_expired", "auth_center_jwt_expired":
			return true
		}
	}
	return false
}
