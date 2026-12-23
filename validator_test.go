package teamsbot_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Jeckerson/teamsbot"
)

const (
	metadataURL = "https://login.botframework.com/v1/.well-known/openidconfiguration"
	keysURL     = "https://login.botframework.com/v1/.well-known/keys"
	emea        = "https://smba.trafficmanager.net/emea/"
)

// generateKey makes a signing key once for each name: making one is most of what
// these tests spend.
var generatedKeys = map[string]*rsa.PrivateKey{}

func generateKey(t *testing.T, name string, bits int) *rsa.PrivateKey {
	t.Helper()
	if key, ok := generatedKeys[name]; ok {
		return key
	}
	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		t.Fatal(err)
	}
	generatedKeys[name] = key
	return key
}

// publishedKey is one entry of the document Microsoft serves.
func publishedKey(id string, key *rsa.PrivateKey, endorsements ...string) map[string]any {
	return map[string]any{
		"kty": "RSA", "use": "sig", "kid": id, "x5t": id, "endorsements": endorsements,
		"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}
}

// login is the network with Microsoft's key service on it. keys and down can be
// changed between requests.
type login struct {
	network
	keys []map[string]any
	down bool
}

func newLogin(keys ...map[string]any) *login {
	l := &login{keys: keys}
	l.respond = func(r *http.Request) (*http.Response, error) {
		if l.down {
			return nil, errors.New("connection refused")
		}
		switch r.URL.String() {
		case metadataURL:
			return response(r, http.StatusOK, `{"jwks_uri":"`+keysURL+`"}`), nil
		case keysURL:
			body, err := json.Marshal(map[string]any{"keys": l.keys})
			return response(r, http.StatusOK, string(body)), err
		}
		return response(r, http.StatusNotFound, ""), nil
	}
	return l
}

// reads is how often the keys were asked for.
func (l *login) reads() int {
	n := 0
	for _, r := range l.seen() {
		if r.URL.String() == metadataURL {
			n++
		}
	}
	return n
}

func (l *login) validator(t *testing.T, app teamsbot.App) *teamsbot.Validator {
	t.Helper()
	v, err := teamsbot.NewValidator(app, l.client())
	if err != nil {
		t.Fatal(err)
	}
	v.Logger, _ = newLogger()
	return v
}

func goodClaims() jwt.MapClaims {
	now := time.Now()
	return jwt.MapClaims{
		"iss": "https://api.botframework.com", "aud": testApp.ID, "serviceurl": emea,
		"nbf": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}
}

func with(claims jwt.MapClaims, key string, value any) jwt.MapClaims {
	claims = maps.Clone(claims)
	if value == nil {
		delete(claims, key)
	} else {
		claims[key] = value
	}
	return claims
}

func sign(t *testing.T, method jwt.SigningMethod, kid string, key any, claims jwt.MapClaims) string {
	t.Helper()
	token := jwt.NewWithClaims(method, claims)
	if kid != "" {
		token.Header["kid"] = kid
	}
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func fromTeams() *teamsbot.Activity {
	return &teamsbot.Activity{ChannelID: teamsbot.ChannelIDTeams, ServiceURL: emea}
}

// Each row changes one thing about a token that the same validator accepts in
// the first row, so a refusal cannot come from the setup.
func TestValidator_AcceptsOnlyATokenTheConnectorSignedForThisActivity(t *testing.T) {
	t.Setenv("GODEBUG", "rsa1024min=0") // lets the test make a key that is too small
	key := generateKey(t, "teams", 2048)
	other := generateKey(t, "other", 2048)
	small := generateKey(t, "small", 1024)
	v := newLogin(
		publishedKey("teams", key, "webchat", "msteams"),
		publishedKey("webchat-only", other, "webchat"),
		publishedKey("no-endorsements", other),
		publishedKey("small", small, "msteams"),
	).validator(t, testApp)
	rs256 := jwt.SigningMethodRS256
	ago := func(d time.Duration) int64 { return time.Now().Add(-d).Unix() }

	for _, tc := range []struct {
		name  string
		token string
		act   *teamsbot.Activity
		ok    bool
		is    error // what the error wraps, when that is part of the API
	}{
		{name: "a good token", ok: true, token: sign(t, rs256, "teams", key, goodClaims())},
		{name: "the same address in another case, without the slash", ok: true,
			token: sign(t, rs256, "teams", key, with(goodClaims(), "serviceurl", "https://SMBA.trafficmanager.net/emea"))},
		{name: "expired within the leeway", ok: true, token: sign(t, rs256, "teams", key, with(goodClaims(), "exp", ago(4*time.Minute)))},

		{name: "expired", token: sign(t, rs256, "teams", key, with(goodClaims(), "exp", ago(6*time.Minute)))},
		{name: "no expiry", token: sign(t, rs256, "teams", key, with(goodClaims(), "exp", nil))},
		{name: "not valid yet", token: sign(t, rs256, "teams", key, with(goodClaims(), "nbf", ago(-6*time.Minute)))},
		{name: "for another bot", token: sign(t, rs256, "teams", key, with(goodClaims(), "aud", "app-2"))},
		{name: "for nobody", token: sign(t, rs256, "teams", key, with(goodClaims(), "aud", nil))},
		{name: "from another issuer", token: sign(t, rs256, "teams", key, with(goodClaims(), "iss", "https://evil.example"))},
		{name: "for another reply address", token: sign(t, rs256, "teams", key, with(goodClaims(), "serviceurl", "https://smba.trafficmanager.net/amer/"))},
		{name: "with no reply address, on an activity that has none either",
			token: sign(t, rs256, "teams", key, with(goodClaims(), "serviceurl", nil)),
			act:   &teamsbot.Activity{ChannelID: teamsbot.ChannelIDTeams}},

		{name: "signed with a key that is not the one it names", token: sign(t, rs256, "teams", other, goodClaims())},
		{name: "signed with an unknown key", token: sign(t, rs256, "unknown", key, goodClaims())},
		{name: "naming no key", token: sign(t, rs256, "", key, goodClaims())},
		{name: "signed with a key that is too small", token: sign(t, rs256, "small", small, goodClaims())},
		{name: "signed with another algorithm of the same key", token: sign(t, jwt.SigningMethodRS512, "teams", key, goodClaims())},
		{name: "signed with a shared secret", token: sign(t, jwt.SigningMethodHS256, "teams", []byte("secret"), goodClaims())},
		{name: "not signed", token: sign(t, jwt.SigningMethodNone, "teams", jwt.UnsafeAllowNoneSignatureType, goodClaims())},
		{name: "not a token", token: "not-a-token"},

		{name: "signed with a key for another channel", is: teamsbot.ErrNotEndorsed, token: sign(t, rs256, "webchat-only", other, goodClaims())},
		{name: "signed with a key for no channel", is: teamsbot.ErrNotEndorsed, token: sign(t, rs256, "no-endorsements", other, goodClaims())},
		{name: "on an activity that names no channel", is: teamsbot.ErrNotEndorsed, token: sign(t, rs256, "teams", key, goodClaims()),
			act: &teamsbot.Activity{ServiceURL: emea}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			act := tc.act
			if act == nil {
				act = fromTeams()
			}
			err := v.Validate(context.Background(), tc.token, act)
			if (err == nil) != tc.ok {
				t.Fatalf("Validate() = %v, want accepted = %v", err, tc.ok)
			}
			if tc.is != nil && !errors.Is(err, tc.is) {
				t.Errorf("Validate() = %v, want it to wrap %v", err, tc.is)
			}
			if errors.Is(err, teamsbot.ErrKeysUnavailable) {
				t.Errorf("Validate() = %v, which blames the keys for a bad token", err)
			}
		})
	}
}

// A single-tenant bot gets tokens from its tenant's issuers and from the shared
// one, all signed with Bot Framework keys. A multi-tenant bot gets only the
// shared one.
func TestValidator_AcceptsTheIssuersOfTheAppType(t *testing.T) {
	key := generateKey(t, "teams", 2048)
	single := teamsbot.App{ID: testApp.ID, Type: teamsbot.SingleTenant, TenantID: "tenant-1"}
	const shared = "https://api.botframework.com"
	tenant := []string{
		"https://login.microsoftonline.com/tenant-1/", "https://login.microsoftonline.com/tenant-1/v2.0",
		"https://sts.windows.net/tenant-1/", "https://sts.windows.net/tenant-1/v2.0",
	}
	foreign := []string{"https://sts.windows.net/tenant-2/", "https://login.microsoftonline.com/tenant-1/v2.0/x", ""}

	for _, tc := range []struct {
		app      teamsbot.App
		accepted []string
		refused  []string
	}{
		{single, append(slices.Clone(tenant), shared), foreign},
		{testApp, []string{shared}, append(slices.Clone(tenant), foreign...)},
	} {
		v := newLogin(publishedKey("teams", key, "msteams")).validator(t, tc.app)
		check := func(issuer string, want bool) {
			token := sign(t, jwt.SigningMethodRS256, "teams", key, with(goodClaims(), "iss", issuer))
			if err := v.Validate(context.Background(), token, fromTeams()); (err == nil) != want {
				t.Errorf("%s bot, issuer %q: Validate() = %v, want accepted = %v", tc.app.Type, issuer, err, want)
			}
		}
		for _, issuer := range tc.accepted {
			check(issuer, true)
		}
		for _, issuer := range tc.refused {
			check(issuer, false)
		}
	}
}

func TestNewValidator_RefusesAnAppThatCannotWork(t *testing.T) {
	for name, app := range map[string]teamsbot.App{
		"no id":                          {Type: teamsbot.MultiTenant},
		"no type":                        {ID: "app-1"},
		"an unknown type":                {ID: "app-1", Type: "UserAssignedMSI"},
		"single tenant without a tenant": {ID: "app-1", Type: teamsbot.SingleTenant, TenantID: " "},
	} {
		if _, err := teamsbot.NewValidator(app, nil); err == nil {
			t.Errorf("%s: NewValidator accepted %+v", name, app)
		}
		if _, err := teamsbot.NewClientCredentials(app, "secret", nil); err == nil {
			t.Errorf("%s: NewClientCredentials accepted %+v", name, app)
		}
	}
}

// validateWith is one validation of a good token signed with the named key.
func validateWith(t *testing.T, v *teamsbot.Validator, kid string, key *rsa.PrivateKey) error {
	t.Helper()
	return v.Validate(context.Background(), sign(t, jwt.SigningMethodRS256, kid, key, goodClaims()), fromTeams())
}

func TestValidator_KeepsTheKeysAndReadsThemAgainTwiceADay(t *testing.T) {
	key := generateKey(t, "teams", 2048)
	synctest.Test(t, func(t *testing.T) {
		l := newLogin(publishedKey("teams", key, "msteams"))
		v := l.validator(t, testApp)
		for range 3 {
			if err := validateWith(t, v, "teams", key); err != nil {
				t.Fatal(err)
			}
		}
		if n := l.reads(); n != 1 {
			t.Fatalf("the keys were read %d times for three tokens, want 1", n)
		}
		time.Sleep(12*time.Hour + time.Second)
		if err := validateWith(t, v, "teams", key); err != nil {
			t.Fatal(err)
		}
		if n := l.reads(); n != 2 {
			t.Errorf("the keys were read %d times after twelve hours, want 2", n)
		}
	})
}

// Microsoft can add a key at any time, so an unknown one is looked for. It can
// also be made up by a stranger, so not more than once a minute.
func TestValidator_LooksForANewKeyAtMostOnceAMinute(t *testing.T) {
	key, added := generateKey(t, "teams", 2048), generateKey(t, "other", 2048)
	synctest.Test(t, func(t *testing.T) {
		l := newLogin(publishedKey("teams", key, "msteams"))
		v := l.validator(t, testApp)
		if err := validateWith(t, v, "teams", key); err != nil {
			t.Fatal(err)
		}
		l.keys = append(l.keys, publishedKey("added", added, "msteams"))
		for range 50 {
			if err := validateWith(t, v, "added", added); err == nil {
				t.Fatal("a key was accepted that had not been read")
			}
		}
		if n := l.reads(); n != 1 {
			t.Fatalf("fifty tokens with an unknown key caused %d reads within a minute, want 1", n)
		}
		time.Sleep(time.Minute + time.Second)
		if err := validateWith(t, v, "added", added); err != nil {
			t.Errorf("the added key was not found after a minute: %v", err)
		}
	})
}

// An outage at Microsoft's side does not silence a bot that has the keys, and is
// logged. A key that Microsoft removed is gone once the keys can be read.
func TestValidator_KeepsTheOldKeysWhenTheyCannotBeRead(t *testing.T) {
	key, next := generateKey(t, "teams", 2048), generateKey(t, "other", 2048)
	synctest.Test(t, func(t *testing.T) {
		l := newLogin(publishedKey("teams", key, "msteams"))
		v := l.validator(t, testApp)
		var logs *logBuffer
		v.Logger, logs = newLogger()
		if err := validateWith(t, v, "teams", key); err != nil {
			t.Fatal(err)
		}

		l.down = true
		time.Sleep(13 * time.Hour)
		if err := validateWith(t, v, "teams", key); err != nil {
			t.Errorf("a known key was refused during an outage: %v", err)
		}
		if line := logs.only(t, "could not read the Bot Framework signing keys"); line["level"] != "ERROR" {
			t.Errorf("level = %v, want ERROR", line["level"])
		}

		l.down, l.keys = false, []map[string]any{publishedKey("next", next, "msteams")}
		time.Sleep(time.Minute + time.Second)
		if err := validateWith(t, v, "next", next); err != nil {
			t.Fatal(err)
		}
		if err := validateWith(t, v, "teams", key); err == nil {
			t.Error("a key that Microsoft removed is still accepted")
		}
	})
}

// "We could not check" is not "the token is bad".
func TestValidator_SaysWhenTheKeysAreUnavailable(t *testing.T) {
	key := generateKey(t, "teams", 2048)
	broken := func(status int, body string) *network { return answering(status, body) }
	for name, n := range map[string]*network{
		"no connection":     {respond: func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") }},
		"an error status":   broken(http.StatusInternalServerError, "{}"),
		"not JSON":          broken(http.StatusOK, "<html>"),
		"no key address":    broken(http.StatusOK, "{}"),
		"an http address":   broken(http.StatusOK, `{"jwks_uri":"http://login.botframework.com/keys"}`),
		"no usable key":     broken(http.StatusOK, `{"jwks_uri":"https://login.botframework.com/keys","keys":[{"kty":"EC","kid":"a"}]}`),
		"a redirected read": {respond: func(r *http.Request) (*http.Response, error) { return redirect(r, "https://evil.example/"), nil }},
	} {
		t.Run(name, func(t *testing.T) {
			v, err := teamsbot.NewValidator(testApp, n.client())
			if err != nil {
				t.Fatal(err)
			}
			v.Logger, _ = newLogger()
			if err := v.FetchKeys(context.Background()); !errors.Is(err, teamsbot.ErrKeysUnavailable) {
				t.Errorf("FetchKeys() = %v, want ErrKeysUnavailable", err)
			}
			if err := validateWith(t, v, "teams", key); !errors.Is(err, teamsbot.ErrKeysUnavailable) {
				t.Errorf("Validate() = %v, want ErrKeysUnavailable", err)
			}
			for _, r := range n.seen() {
				if r.URL.Host != "login.botframework.com" {
					t.Errorf("the keys were asked for at %s", r.URL.Host)
				}
			}
		})
	}
}

// The first message can be from somebody who has already hung up. The keys are
// for everybody, so the read finishes.
func TestValidator_AReadOutlivesTheRequestThatStartedIt(t *testing.T) {
	key := generateKey(t, "teams", 2048)
	l := newLogin(publishedKey("teams", key, "msteams"))
	inner := l.respond
	l.respond = func(r *http.Request) (*http.Response, error) {
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		return inner(r)
	}
	v := l.validator(t, testApp)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := v.FetchKeys(ctx); err != nil {
		t.Errorf("FetchKeys() = %v, want the keys read", err)
	}
}

// An error ends up in a log, so none of them carries the token.
func TestValidator_NoErrorCarriesTheToken(t *testing.T) {
	key := generateKey(t, "teams", 2048)
	v := newLogin(publishedKey("teams", key, "msteams")).validator(t, testApp)
	for _, claims := range []jwt.MapClaims{
		with(goodClaims(), "aud", "app-2"), with(goodClaims(), "iss", "https://evil.example"),
		with(goodClaims(), "serviceurl", "https://evil.example/"), with(goodClaims(), "exp", 1),
	} {
		token := sign(t, jwt.SigningMethodRS256, "teams", key, claims)
		err := v.Validate(context.Background(), token, fromTeams())
		if err == nil {
			t.Fatal("accepted")
		}
		for _, part := range strings.Split(token, ".") {
			if strings.Contains(err.Error(), part) {
				t.Errorf("the error carries part of the token: %v", err)
			}
		}
	}
}
