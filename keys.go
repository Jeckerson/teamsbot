package teamsbot

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// botFrameworkIssuer is the token issuer the connector uses.
	botFrameworkIssuer = "https://api.botframework.com"
	// botFrameworkMetadataURL is the fixed address that names where the signing
	// keys are. Single-tenant bots use it too: their tokens can name the
	// tenant's issuer, and are still signed with the Bot Framework's keys.
	botFrameworkMetadataURL = "https://login.botframework.com/v1/.well-known/openidconfiguration"
)

const (
	// keyMaxAge is how old the cached keys get before they are read again.
	// Microsoft asks for at least once every 24 hours.
	keyMaxAge = 12 * time.Hour
	// keyRetryFloor is the shortest time between two reads. An unknown key id
	// causes a read, and anyone can send a token with a made-up key id, so
	// without a floor a stranger could make the bot call Microsoft at will.
	keyRetryFloor = time.Minute
	// keyFetchTimeout bounds one read of the metadata and the keys together.
	keyFetchTimeout = 10 * time.Second
	// maxKeyDocument bounds each document. The key set was about 750 KB when
	// this was written.
	maxKeyDocument = 8 << 20
)

// ErrKeysUnavailable means Microsoft's signing keys could not be read, so a
// token could be neither accepted nor refused.
var ErrKeysUnavailable = errors.New("teamsbot: the Bot Framework signing keys are unavailable")

// errUnknownKey means the key set was read and does not hold the token's key.
var errUnknownKey = errors.New("the token's key is not a Bot Framework signing key")

// signingKey is one of the Bot Framework's keys and the channels it may speak
// for.
type signingKey struct {
	public *rsa.PublicKey
	// endorsements are the channel ids Microsoft lets this key sign for. The Bot
	// Framework signs for many channels with different keys, so a valid
	// signature alone does not prove that an activity came from Teams.
	endorsements []string
}

func (k signingKey) endorsedFor(channelID string) bool {
	return channelID != "" && slices.Contains(k.endorsements, channelID)
}

// keySet is a cached copy of the Bot Framework's signing keys. It is safe for
// concurrent use.
type keySet struct {
	client *http.Client

	// refreshing is held during a read, so that concurrent callers share one. It
	// is separate from mu so that a slow read does not hold up a token whose key
	// is already known.
	refreshing sync.Mutex

	mu      sync.RWMutex
	keys    map[string]signingKey
	readAt  time.Time // the last read that worked
	triedAt time.Time // the last read, whatever its result
	lastErr error     // the result of the last read
}

// lookup returns the key named kid, reading the key set first when it is old or
// does not hold kid.
//
// A read that fails does not lose a key that is already known: an outage at
// Microsoft's side must not silence a bot that was working.
func (s *keySet) lookup(ctx context.Context, kid string, log *slog.Logger) (signingKey, error) {
	key, known, fresh := s.cached(kid)
	if known && fresh {
		return key, nil
	}
	if !known {
		s.refreshing.Lock()
	} else if !s.refreshing.TryLock() {
		return key, nil // old, and somebody is already reading a new copy
	}
	defer s.refreshing.Unlock()

	// Somebody else may have read a new copy while this waited for the lock.
	if key, known, fresh = s.cached(kid); known && fresh {
		return key, nil
	}
	err := s.refresh(ctx, log)
	key, known, _ = s.cached(kid)
	switch {
	case known:
		return key, nil
	case err != nil:
		return signingKey{}, fmt.Errorf("%w: %w", ErrKeysUnavailable, err)
	default:
		return signingKey{}, errUnknownKey
	}
}

// cached returns the key named kid, whether it is known, and whether the copy is
// recent enough to use without a read.
func (s *keySet) cached(kid string) (key signingKey, known, fresh bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	key, known = s.keys[kid]
	return key, known, s.keys != nil && time.Since(s.readAt) < keyMaxAge
}

// refresh reads the key set, unless the last read is more recent than
// keyRetryFloor. It returns the result of the last read, so a caller inside the
// floor learns why there are no keys. The caller holds refreshing.
func (s *keySet) refresh(ctx context.Context, log *slog.Logger) error {
	s.mu.RLock()
	triedAt, lastErr := s.triedAt, s.lastErr
	s.mu.RUnlock()
	if !triedAt.IsZero() && time.Since(triedAt) < keyRetryFloor {
		return lastErr
	}

	// The keys serve every request, so the read does not end with the request
	// that happened to start it.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keyFetchTimeout)
	defer cancel()
	keys, err := s.fetch(ctx)
	if err != nil {
		log.Error("teamsbot: could not read the Bot Framework signing keys", "err", err.Error())
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.triedAt, s.lastErr = time.Now(), err
	if err == nil {
		s.keys, s.readAt = keys, s.triedAt
	}
	return err
}

// fetch reads the metadata and then the keys it points to.
func (s *keySet) fetch(ctx context.Context) (map[string]signingKey, error) {
	var metadata struct {
		KeysURL string `json:"jwks_uri"`
	}
	if err := s.getJSON(ctx, botFrameworkMetadataURL, &metadata); err != nil {
		return nil, fmt.Errorf("read the OpenID metadata: %w", err)
	}
	if !strings.HasPrefix(metadata.KeysURL, "https://") {
		return nil, errors.New("the OpenID metadata names no https jwks_uri")
	}

	var document struct {
		Keys []jsonWebKey `json:"keys"`
	}
	if err := s.getJSON(ctx, metadata.KeysURL, &document); err != nil {
		return nil, fmt.Errorf("read the signing keys: %w", err)
	}
	keys := make(map[string]signingKey, len(document.Keys))
	for _, k := range document.Keys {
		// A key this cannot use is left out and the others still count, so a new
		// kind of key does not take the bot down.
		if public, ok := k.rsaPublicKey(); ok {
			keys[k.ID] = signingKey{public: public, endorsements: k.Endorsements}
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("the key document holds no usable RSA key")
	}
	return keys, nil
}

func (s *keySet) getJSON(ctx context.Context, address string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxKeyDocument)).Decode(into)
}

// jsonWebKey is one key of the document, with Microsoft's endorsements property.
type jsonWebKey struct {
	Type         string   `json:"kty"`
	ID           string   `json:"kid"`
	Modulus      string   `json:"n"`
	Exponent     string   `json:"e"`
	Endorsements []string `json:"endorsements"`
}

// The smallest key accepted. Smaller ones are not safe to verify with.
const minKeyBits = 2048

func (k jsonWebKey) rsaPublicKey() (*rsa.PublicKey, bool) {
	if k.Type != "RSA" || k.ID == "" {
		return nil, false
	}
	n, errN := base64.RawURLEncoding.DecodeString(strings.TrimRight(k.Modulus, "="))
	e, errE := base64.RawURLEncoding.DecodeString(strings.TrimRight(k.Exponent, "="))
	if errN != nil || errE != nil || len(e) == 0 || len(e) > 4 {
		return nil, false
	}
	key := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	if key.N.BitLen() < minKeyBits || key.E < 3 || key.E%2 == 0 {
		return nil, false
	}
	return key, true
}
