package provider

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"
)

func (a *aicodexAuthManager) bearer(ctx context.Context, server, generation string) (string, error) {
	return a.bearerRejecting(ctx, server, generation, "")
}

func (a *aicodexAuthManager) bearerRejecting(ctx context.Context, server, generation, rejectedAccess string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := a.current(); err != nil {
		return "", err
	}
	a.mu.Lock()
	current, err := a.currentLocked()
	if err != nil || current.Server != server || current.Generation != generation {
		a.mu.Unlock()
		return "", ErrAICodexLoginRequired
	}
	pending := a.refresh
	if pending == nil && !current.NeedsVerify && current.Access != rejectedAccess && time.Now().Before(current.RefreshAfter) {
		a.mu.Unlock()
		return current.Access, nil
	}

	// Rotate a refresh token once even if many requests arrive during its
	// window. Cancellation is owned by the session, not the first caller.
	if pending == nil {
		refreshCtx, cancel := context.WithTimeout(context.Background(), 2*aicodexHTTPTimeout)
		pending = &aicodexRefresh{done: make(chan struct{}), cancel: cancel, rejected: rejectedAccess}
		a.refresh = pending
		go a.runRefresh(refreshCtx, current, pending)
	}
	a.mu.Unlock()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-pending.done:
		if pending.err != nil {
			return "", pending.err
		}
		a.mu.Lock()
		current, err := a.currentLocked()
		a.mu.Unlock()
		if err != nil || current.Server != server || current.Generation != generation || current.NeedsVerify {
			return "", ErrAICodexLoginRequired
		}
		return current.Access, nil
	}
}

func (a *aicodexAuthManager) runRefresh(ctx context.Context, previous *aicodexCredential, pending *aicodexRefresh) {
	defer pending.cancel()
	release, err := a.process.lock()
	if err != nil {
		a.finishUnchangedRefresh(pending, err)
		return
	}
	invalidated := false
	defer func() {
		release()
		if invalidated {
			a.changed()
		}
	}()
	if err := ctx.Err(); err != nil {
		a.finishUnchangedRefresh(pending, ErrAICodexLoginRequired)
		return
	}
	latest, err := a.latestForRefresh(previous, pending)
	if err != nil {
		a.finishUnchangedRefresh(pending, err)
		return
	}
	if !latest.NeedsVerify && latest.Access != pending.rejected && time.Now().Before(latest.RefreshAfter) {
		a.finishUnchangedRefresh(pending, nil)
		return
	}
	candidate, err := a.refreshCandidate(ctx, latest, pending)
	if err == nil {
		// The gateway verifies signature and identity. Vendor JWT fields
		// parsed by this client could not authorize a different account.
		var principal aicodexPrincipal
		if candidate.Desktop != nil {
			principal, err = a.desktopBrokerPrincipal(ctx, candidate.Desktop, aicodexOAuthTokens{Access: candidate.Access})
		} else {
			principal, err = a.identify(ctx, candidate.Server, candidate.Access)
		}
		if err == nil && principal.Subject != candidate.Principal.Subject {
			err = ErrAICodexLoginRequired
		}
	}
	invalidated = a.finishRefresh(candidate, pending, err)
}

func (a *aicodexAuthManager) refreshCandidate(ctx context.Context, previous *aicodexCredential, pending *aicodexRefresh) (*aicodexCredential, error) {
	if previous.NeedsVerify && previous.Access != pending.rejected && time.Now().Before(previous.RefreshAfter) {
		return previous, nil
	}
	var tokens aicodexOAuthTokens
	var err error
	if previous.Desktop != nil {
		tokens, err = a.desktopBrokerRefresh(ctx, previous.Desktop, previous.Refresh)
	} else {
		tokens, err = a.token(ctx, previous.Config, url.Values{
			"grant_type":    {"refresh_token"},
			"refresh_token": {previous.Refresh},
		})
	}
	if err != nil {
		return previous, err
	}
	renewed := *previous
	renewed.apply(tokens)
	renewed.NeedsVerify = true

	// The issuer may already have revoked the old refresh token. Save the
	// rotation before contacting the gateway again, but quarantine the new
	// token until identity is confirmed. A network failure or app restart
	// can resume verification without reusing the revoked token.
	a.write.Lock()
	defer a.write.Unlock()
	a.mu.Lock()
	active := a.refresh == pending && a.credential == previous
	a.mu.Unlock()
	if !active {
		return previous, ErrAICodexLoginRequired
	}
	if err := a.store.save(&renewed); err != nil {
		return previous, err
	}
	a.mu.Lock()
	a.credential = &renewed
	a.mu.Unlock()
	return &renewed, nil
}

func (a *aicodexAuthManager) finishRefresh(candidate *aicodexCredential, pending *aicodexRefresh, err error) bool {
	next := *candidate
	next.NeedsVerify = false
	a.write.Lock()
	a.mu.Lock()
	active := a.refresh == pending && a.credential == candidate
	a.mu.Unlock()
	invalidated := false
	switch {
	case !active:
		err = ErrAICodexLoginRequired
	case err == nil:
		err = a.store.save(&next)
	case aicodexRelogin(err):
		invalidated = true
		if removeErr := a.removeSession(); removeErr != nil {
			err = errors.Join(ErrAICodexLoginRequired, removeErr)
		} else {
			err = ErrAICodexLoginRequired
		}
	}
	a.mu.Lock()
	if active {
		switch {
		case invalidated:
			a.credential = nil
		case err == nil:
			a.credential = &next
		}
		a.refresh = nil
	}
	pending.err = err
	close(pending.done)
	a.mu.Unlock()
	a.write.Unlock()
	return invalidated
}

// finishUnchangedRefresh leaves the secure store and its revision intact.
func (a *aicodexAuthManager) finishUnchangedRefresh(pending *aicodexRefresh, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.refresh == pending {
		a.refresh = nil
	}
	pending.err = err
	close(pending.done)
}

func aicodexRelogin(err error) bool {
	if errors.Is(err, ErrAICodexLoginRequired) {
		return true
	}
	var upstream aicodexProtocolError
	return errors.As(err, &upstream) && upstream.stage == "account verification" && upstream.status == http.StatusUnauthorized
}

// apply keeps the last refresh token when the issuer does not rotate it. A
// short-lived access token is refreshed only once most of its TTL has elapsed.
func (c *aicodexCredential) apply(tokens aicodexOAuthTokens) {
	ttl := time.Duration(tokens.ExpiresIn) * time.Second
	c.Access = tokens.Access
	if tokens.Refresh != "" {
		c.Refresh = tokens.Refresh
	}
	c.Expires = time.Now().Add(ttl)
	c.RefreshAfter = c.Expires.Add(-min(time.Minute, ttl/5))
}
