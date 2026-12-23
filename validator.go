package teamsbot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// ErrNotEndorsed means a token's signature is valid and its key may not sign for
// the channel the activity names. Microsoft asks for a 403 here.
var ErrNotEndorsed = errors.New("teamsbot: the token's signing key is not endorsed for this channel")

// clockLeeway is how far the two clocks may differ. Microsoft's value.
const clockLeeway = 5 * time.Minute

// Validator checks that an inbound activity was sent by the Bot Connector to
// this bot. It is safe for concurrent use.
type Validator struct {
	// Logger gets a line when Microsoft's signing keys cannot be read. nil means
	// slog.Default. Set it before the first use.
	Logger *slog.Logger

	app    App
	keys   *keySet
	parser *jwt.Parser
}

// NewValidator returns a validator for app. client reads Microsoft's signing
// keys, and nil means a plain client with a timeout.
//
// The keys are read when the first token arrives and then kept, and read again
// twice a day and when a token names a key that is not known. Call FetchKeys at
// start-up to find out early that Microsoft cannot be reached.
func NewValidator(app App, client *http.Client) (*Validator, error) {
	if err := app.check(); err != nil {
		return nil, err
	}
	return &Validator{
		app:  app,
		keys: &keySet{client: withoutRedirects(client)},
		parser: jwt.NewParser(
			jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
			jwt.WithAudience(app.ID),
			jwt.WithExpirationRequired(),
			jwt.WithLeeway(clockLeeway),
		),
	}, nil
}

// FetchKeys reads Microsoft's signing keys now. An error wraps
// ErrKeysUnavailable. Calling it is optional: Validate reads them when it needs
// to.
func (v *Validator) FetchKeys(ctx context.Context) error {
	v.keys.refreshing.Lock()
	defer v.keys.refreshing.Unlock()
	if err := v.keys.refresh(ctx, v.logger()); err != nil {
		return fmt.Errorf("%w: %w", ErrKeysUnavailable, err)
	}
	return nil
}

func (v *Validator) logger() *slog.Logger {
	if v.Logger != nil {
		return v.Logger
	}
	return slog.Default()
}

// claims is what is read from a token. serviceurl is specific to the Bot
// Framework and ties the token to one reply address.
type claims struct {
	ServiceURL string `json:"serviceurl"`
	jwt.RegisteredClaims
}

// Validate returns nil when token proves that the Bot Connector sent act to this
// bot. These all have to hold:
//
//   - the token is signed with RS256 by a current Bot Framework key;
//   - that key is endorsed for act's channel, or the error is ErrNotEndorsed;
//   - its issuer is the Bot Framework or, for a single-tenant bot, its tenant;
//   - its audience is this bot;
//   - it is within its lifetime, give or take five minutes;
//   - its serviceurl claim is act's serviceUrl. Without this a genuine token
//     could be replayed with another reply address, and the bot would send its
//     own token there.
//
// An error that wraps ErrKeysUnavailable says nothing about the token.
func (v *Validator) Validate(ctx context.Context, token string, act *Activity) error {
	var (
		got claims
		key signingKey
	)
	_, err := v.parser.ParseWithClaims(token, &got, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		var err error
		if key, err = v.keys.lookup(ctx, kid, v.logger()); err != nil {
			return nil, err
		}
		return key.public, nil
	})
	if err != nil {
		return fmt.Errorf("teamsbot: the token is not valid: %w", err)
	}
	if !slices.Contains(v.app.issuers(), got.Issuer) {
		return fmt.Errorf("teamsbot: the token is not valid: issuer %q is not accepted", got.Issuer)
	}
	if got.ServiceURL == "" || !sameServiceURL(got.ServiceURL, act.ServiceURL) {
		return fmt.Errorf("teamsbot: the token is not valid: it is for a serviceUrl on host %q, and the activity's is on host %q",
			hostOf(got.ServiceURL), hostOf(act.ServiceURL))
	}
	if !key.endorsedFor(act.ChannelID) {
		return ErrNotEndorsed
	}
	return nil
}

// sameServiceURL compares two service addresses without regard to case or to a
// slash at the end, which Teams is not consistent about.
func sameServiceURL(a, b string) bool {
	return strings.EqualFold(strings.TrimRight(a, "/"), strings.TrimRight(b, "/"))
}
