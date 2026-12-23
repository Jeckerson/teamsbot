// Package teamsbottest tests a bot built with teamsbot, without a Microsoft
// account and without a network.
//
// A [Connector] stands in for Microsoft. It signs the activities it delivers
// with a key of its own, and its Client serves that key where the bot looks for
// Microsoft's. The bot under test runs its real checks, so nothing in it has to
// be switched off for a test.
package teamsbottest

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Jeckerson/teamsbot"
)

const (
	// ServiceURL is the reply address in the activities Message makes: the shape
	// Teams sends, a regional path on the public cloud's host.
	ServiceURL = "https://smba.trafficmanager.net/emea/"
	// TenantID is the tenant in the activities Message makes when the app is
	// MultiTenant. For a SingleTenant app it is the app's own.
	TenantID = "tenant-1"
	// BotToken is the access token the bot is given.
	BotToken = "fake-bot-token"
)

const keyID = "teamsbottest-key"

// Connector stands in for Microsoft: the Bot Connector, and the two login
// services. It is safe for concurrent use.
type Connector struct {
	// Respond answers what the bot sends, for a test about a refusal or a list of
	// members. nil accepts everything and names it "message-1", "message-2" and so
	// on. Set it before the bot sends anything.
	Respond http.HandlerFunc

	tb  testing.TB
	app teamsbot.App
	key *rsa.PrivateKey

	mu   sync.Mutex
	sent []Sent
}

// Sent is one request the bot made to the Bot Connector.
type Sent struct {
	Method string
	// Path is the path as it was sent, before anything decodes it.
	Path   string
	Query  string
	Header http.Header
	// Activity is the body, decoded. nil when there was none.
	Activity map[string]any
}

// NewConnector returns a connector that talks to app.
func NewConnector(tb testing.TB, app teamsbot.App) *Connector {
	tb.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		tb.Fatalf("teamsbottest: generate a key: %v", err)
	}
	return &Connector{tb: tb, app: app, key: key}
}

// Client is what to give NewValidator, NewClientCredentials and NewClient in
// place of a real client. A request to a host that is not Microsoft's fails.
func (c *Connector) Client() *http.Client {
	return &http.Client{Transport: roundTripper(c.roundTrip)}
}

// Message is a message from one person in a personal chat. Change any field
// before you deliver it.
func (c *Connector) Message(text string) map[string]any {
	tenant := TenantID
	if c.app.Type == teamsbot.SingleTenant {
		tenant = c.app.TenantID
	}
	return map[string]any{
		"type":         "message",
		"id":           "activity-1",
		"channelId":    teamsbot.ChannelIDTeams,
		"serviceUrl":   ServiceURL,
		"from":         map[string]any{"id": "29:user-1", "name": "Ada"},
		"recipient":    map[string]any{"id": "28:bot-1", "name": "Echo"},
		"conversation": map[string]any{"id": "a:conversation-1", "conversationType": "personal"},
		"channelData":  map[string]any{"tenant": map[string]any{"id": tenant}},
		"text":         text,
	}
}

// Request is a signed request that carries activity, which is anything that
// encodes to its JSON.
func (c *Connector) Request(activity any) *http.Request {
	c.tb.Helper()
	body, err := json.Marshal(activity)
	if err != nil {
		c.tb.Fatalf("teamsbottest: encode the activity: %v", err)
	}
	var address struct {
		ServiceURL string `json:"serviceUrl"`
	}
	if err := json.Unmarshal(body, &address); err != nil {
		c.tb.Fatalf("teamsbottest: the activity is not an object: %v", err)
	}
	now := time.Now()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss":        "https://api.botframework.com",
		"aud":        c.app.ID,
		"serviceurl": address.ServiceURL,
		"nbf":        now.Unix(),
		"exp":        now.Add(time.Hour).Unix(),
	})
	token.Header["kid"] = keyID
	signed, err := token.SignedString(c.key)
	if err != nil {
		c.tb.Fatalf("teamsbottest: sign the token: %v", err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/messages", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+signed)
	return r
}

// Deliver sends activity to the bot's handler and returns its answer.
func (c *Connector) Deliver(bot http.Handler, activity any) *httptest.ResponseRecorder {
	c.tb.Helper()
	w := httptest.NewRecorder()
	bot.ServeHTTP(w, c.Request(activity))
	return w
}

// Sent is everything the bot has sent so far, in order.
func (c *Connector) Sent() []Sent {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.sent)
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (c *Connector) roundTrip(r *http.Request) (*http.Response, error) {
	var body []byte
	if r.Body != nil {
		defer r.Body.Close()
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
	}
	w := httptest.NewRecorder()
	switch host := r.URL.Hostname(); {
	case host == "login.botframework.com":
		c.serveKeys(w, r)
	case host == "login.microsoftonline.com":
		writeJSON(w, map[string]any{"token_type": "Bearer", "expires_in": 3600, "access_token": BotToken})
	case host == "smba.trafficmanager.net":
		if err := c.serveConnector(w, r, body); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("teamsbottest: the bot called %s, which is not Microsoft's", host)
	}
	resp := w.Result()
	resp.Request = r
	return resp, nil
}

func (c *Connector) serveKeys(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/openidconfiguration") {
		writeJSON(w, map[string]any{"jwks_uri": "https://login.botframework.com/v1/.well-known/keys"})
		return
	}
	writeJSON(w, map[string]any{"keys": []any{map[string]any{
		"kty":          "RSA",
		"kid":          keyID,
		"n":            base64.RawURLEncoding.EncodeToString(c.key.N.Bytes()),
		"e":            base64.RawURLEncoding.EncodeToString(big.NewInt(int64(c.key.E)).Bytes()),
		"endorsements": []string{teamsbot.ChannelIDTeams},
	}}})
}

func (c *Connector) serveConnector(w http.ResponseWriter, r *http.Request, body []byte) error {
	s := Sent{Method: r.Method, Path: r.URL.EscapedPath(), Query: r.URL.RawQuery, Header: r.Header.Clone()}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &s.Activity); err != nil {
			return fmt.Errorf("teamsbottest: the bot sent a body that is not an activity: %w", err)
		}
	}
	c.mu.Lock()
	c.sent = append(c.sent, s)
	n := len(c.sent)
	c.mu.Unlock()

	if c.Respond != nil {
		r = r.Clone(r.Context())
		r.Body = io.NopCloser(bytes.NewReader(body))
		c.Respond(w, r)
		return nil
	}
	writeJSON(w, map[string]any{"id": fmt.Sprintf("message-%d", n)})
	return nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
