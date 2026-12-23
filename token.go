package teamsbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// connectorScope asks for every permission the app registration was given on the
// Bot Connector.
const connectorScope = "https://api.botframework.com/.default"

// tokenRefreshMargin is how long before its end a token is replaced, so that a
// request in flight does not carry one that has just expired.
const tokenRefreshMargin = time.Minute

// TokenProvider gives the bot's own access token for the Bot Connector. Client
// asks for one before every request, so an implementation should cache.
//
// ClientCredentials is the usual one. Implement it yourself to use a certificate
// or a managed identity.
type TokenProvider interface {
	Token(ctx context.Context) (string, error)
}

// ClientCredentials gets the bot's token with its client secret, and keeps it
// until shortly before it expires. It is safe for concurrent use. Share one
// between a Client and an ImageFetcher.
type ClientCredentials struct {
	url    string
	form   url.Values
	client *http.Client

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

// NewClientCredentials returns a provider for app with the given client secret.
// client makes the token request, and nil means a plain client with a timeout.
func NewClientCredentials(app App, secret string, client *http.Client) (*ClientCredentials, error) {
	if err := app.check(); err != nil {
		return nil, err
	}
	if secret == "" {
		return nil, errors.New("teamsbot: the client secret is empty")
	}
	return &ClientCredentials{
		url: app.tokenURL(),
		form: url.Values{
			"grant_type":    {"client_credentials"},
			"client_id":     {app.ID},
			"client_secret": {secret},
			"scope":         {connectorScope},
		},
		client: withoutRedirects(client),
	}, nil
}

// Token returns the current token, asking Microsoft for a new one when there is
// none or it is about to expire. Callers that arrive together share one request.
func (p *ClientCredentials) Token(ctx context.Context) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.token != "" && time.Now().Before(p.expiresAt) {
		return p.token, nil
	}
	token, lifetime, err := p.request(ctx)
	if err != nil {
		return "", fmt.Errorf("teamsbot: request a bot token: %w", err)
	}
	p.token, p.expiresAt = token, time.Now().Add(lifetime-tokenRefreshMargin)
	return token, nil
}

func (p *ClientCredentials) request(ctx context.Context) (token string, lifetime time.Duration, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, strings.NewReader(p.form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := p.client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, newStatusError(resp)
	}
	var answer struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"` // seconds
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer); err != nil {
		return "", 0, fmt.Errorf("decode the answer: %w", err)
	}
	if answer.AccessToken == "" {
		return "", 0, errors.New("the answer has no access_token")
	}
	return answer.AccessToken, time.Duration(answer.ExpiresIn) * time.Second, nil
}
