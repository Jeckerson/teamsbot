package teamsbot_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"github.com/Jeckerson/teamsbot"
	"github.com/Jeckerson/teamsbot/teamsbottest"
)

// bot records everything that gets past the handler's checks.
type bot struct {
	mu       sync.Mutex
	messages []*teamsbot.Activity
	added    []*teamsbot.Activity
	taps     []string // the data of each Action.Execute tap
	claimed  map[string]bool
	claims   int
	rejected []teamsbot.Rejection
	claimErr error
}

func (b *bot) onMessage(_ context.Context, act *teamsbot.Activity) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.messages = append(b.messages, act)
	return nil
}

func (b *bot) onBotAdded(_ context.Context, act *teamsbot.Activity) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.added = append(b.added, act)
	return nil
}

func (b *bot) onTap(_ context.Context, _ *teamsbot.Activity, data json.RawMessage) (any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.taps = append(b.taps, string(data))
	return card("Thanks"), nil
}

func (b *bot) Claim(_ context.Context, conversationID, activityID string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.claims++
	if b.claimErr != nil {
		return false, b.claimErr
	}
	key := conversationID + "\n" + activityID
	if b.claimed[key] {
		return false, nil
	}
	if b.claimed == nil {
		b.claimed = map[string]bool{}
	}
	b.claimed[key] = true
	return true, nil
}

func (b *bot) onRejected(reason teamsbot.Rejection) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.rejected = append(b.rejected, reason)
}

func (b *bot) reached() int { return len(b.messages) + len(b.added) + len(b.taps) + b.claims }

// endpoint is a bot behind a real handler, the connector that talks to it, and
// what the handler logged.
type endpoint struct {
	*bot
	connector *teamsbottest.Connector
	handler   http.Handler
	logs      *logBuffer
}

// newEndpoint wires every function to the bot, and lets change adjust that.
func newEndpoint(t *testing.T, change func(cfg *teamsbot.HandlerConfig)) *endpoint {
	t.Helper()
	b, connector := &bot{}, teamsbottest.NewConnector(t, testApp)
	validator, err := teamsbot.NewValidator(testApp, connector.Client())
	if err != nil {
		t.Fatal(err)
	}
	logger, logs := newLogger()
	validator.Logger = logger
	cfg := teamsbot.HandlerConfig{
		Validator: validator, Tenants: teamsbot.AllowTenants(teamsbottest.TenantID),
		OnMessage: b.onMessage, OnBotAdded: b.onBotAdded, OnRejected: b.onRejected, Claims: b,
		Actions: map[string]teamsbot.ActionFunc{"form.answer": b.onTap},
		Logger:  logger,
	}
	if change != nil {
		change(&cfg)
	}
	h, err := teamsbot.NewHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &endpoint{bot: b, connector: connector, handler: h, logs: logs}
}

func (e *endpoint) deliver(activity any) *httptest.ResponseRecorder {
	return e.connector.Deliver(e.handler, activity)
}

func (e *endpoint) install() map[string]any {
	act := e.connector.Message("")
	act["type"] = "conversationUpdate"
	act["membersAdded"] = []any{act["recipient"]}
	delete(act, "text")
	return act
}

func (e *endpoint) tap() map[string]any {
	act := e.connector.Message("")
	act["type"], act["name"] = "invoke", "adaptiveCard/action"
	act["value"] = map[string]any{"action": map[string]any{"verb": "form.answer", "data": map[string]any{"form_id": 7}}}
	return act
}

// kinds is one activity of every type in the Bot Framework's schema.
func (e *endpoint) kinds() map[string]map[string]any {
	kinds := map[string]map[string]any{"message": e.connector.Message("hi"), "install": e.install(), "tap": e.tap()}
	for _, typ := range []string{
		"contactRelationUpdate", "endOfConversation", "event", "installationUpdate", "messageDelete", "messageUpdate",
		"messageReaction", "suggestion", "trace", "typing", "handoff", "command", "commandResult", "invoke", "",
	} {
		act := e.connector.Message("")
		act["type"] = typ
		kinds["type "+typ] = act
	}
	return kinds
}

// The checks come before the activity's type is looked at, so none of them can
// be missing for one type.
func TestHandler_ARefusedActivityReachesNothingWhateverItsType(t *testing.T) {
	keep := func(map[string]any) {}
	for _, tc := range []struct {
		name   string
		status int
		reason teamsbot.Rejection
		change func(act map[string]any)
		sent   func(r *http.Request)
	}{
		{name: "no token", status: 401, change: keep, sent: func(r *http.Request) { r.Header.Del("Authorization") }},
		{name: "a token of another kind", status: 401, change: keep, sent: func(r *http.Request) { r.Header.Set("Authorization", "Basic YTpi") }},
		{name: "a bad token", status: 401, change: keep, sent: func(r *http.Request) { r.Header.Set("Authorization", "Bearer x.y.z") }},
		{name: "a reply address that is not Microsoft's", status: 403,
			change: func(act map[string]any) { act["serviceUrl"] = "https://smba.trafficmanager.net.evil.example/emea/" }},
		{name: "a channel the key may not sign for", status: 403, change: func(act map[string]any) { act["channelId"] = "webchat" }},
		{name: "no channel", status: 403, change: func(act map[string]any) { delete(act, "channelId") }},
		{name: "no tenant", status: 200, reason: teamsbot.RejectedTenantMissing, change: func(act map[string]any) { delete(act, "channelData") }},
		{name: "another tenant", status: 200, reason: teamsbot.RejectedTenantNotAllowed,
			change: func(act map[string]any) {
				act["channelData"] = map[string]any{"tenant": map[string]any{"id": "tenant-2"}}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpoint(t, nil)
			kinds := e.kinds()
			for kind, act := range kinds {
				tc.change(act)
				r := e.connector.Request(act)
				if tc.sent != nil {
					tc.sent(r)
				}
				w := httptest.NewRecorder()
				e.handler.ServeHTTP(w, r)
				if w.Code != tc.status {
					t.Errorf("%s: status = %d, want %d", kind, w.Code, tc.status)
				}
				if challenge := w.Header().Get("WWW-Authenticate"); (challenge == "Bearer") != (tc.status == 401) {
					t.Errorf("%s: WWW-Authenticate = %q with status %d", kind, challenge, w.Code)
				}
			}
			if n := e.reached(); n != 0 {
				t.Errorf("%d calls got past the checks", n)
			}
			var want []teamsbot.Rejection
			if tc.reason != "" {
				want = slices.Repeat([]teamsbot.Rejection{tc.reason}, len(kinds))
			}
			if !slices.Equal(e.rejected, want) {
				t.Errorf("rejected = %v, want %v", e.rejected, want)
			}
			for _, name := range []string{"user-1", "Ada", "conversation-1", "tenant-1", "tenant-2", "bot-1"} {
				if strings.Contains(e.logs.String(), name) {
					t.Errorf("the log names %q:\n%s", name, e.logs)
				}
			}
		})
	}
}

// An activity from another channel, signed with a key that may sign for that
// channel, is genuine and still not for this bot.
func TestHandler_DropsAnotherChannelEvenWithTheRightKey(t *testing.T) {
	key := generateKey(t, "other", 2048)
	validator := newLogin(publishedKey("webchat", key, "webchat")).validator(t, testApp)
	e := newEndpoint(t, func(cfg *teamsbot.HandlerConfig) { cfg.Validator = validator })
	act := e.connector.Message("hi")
	act["channelId"] = "webchat"
	r := e.connector.Request(act)
	r.Header.Set("Authorization", "Bearer "+sign(t, jwt.SigningMethodRS256, "webchat", key, goodClaims()))
	w := httptest.NewRecorder()

	e.handler.ServeHTTP(w, r)

	if w.Code != http.StatusOK || !slices.Equal(e.rejected, []teamsbot.Rejection{teamsbot.RejectedChannel}) || e.reached() != 0 {
		t.Errorf("status %d, rejected %v, %d calls; want 200, the channel and none", w.Code, e.rejected, e.reached())
	}
}

// The control for the tests above, and the re-delivery rule for each type that
// is served: the second delivery is answered and runs nothing.
func TestHandler_AnActivityRunsOnceHoweverOftenItIsDelivered(t *testing.T) {
	for name, tc := range map[string]struct {
		act  func(e *endpoint) map[string]any
		runs func(e *endpoint) int
	}{
		"message": {func(e *endpoint) map[string]any { return e.connector.Message("hi") }, func(e *endpoint) int { return len(e.messages) }},
		"install": {(*endpoint).install, func(e *endpoint) int { return len(e.added) }},
		"tap":     {(*endpoint).tap, func(e *endpoint) int { return len(e.taps) }},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEndpoint(t, nil)
			for i := range 2 {
				if w := e.deliver(tc.act(e)); w.Code != http.StatusOK {
					t.Fatalf("delivery %d: status = %d, want 200", i+1, w.Code)
				}
			}
			if n := tc.runs(e); n != 1 {
				t.Errorf("it ran %d times, want 1", n)
			}
			if !slices.Equal(e.rejected, []teamsbot.Rejection{teamsbot.RejectedDuplicate}) {
				t.Errorf("rejected = %v, want one duplicate", e.rejected)
			}
			if line := e.logs.only(t, "already received"); line["level"] != "INFO" {
				t.Errorf("level = %v, want INFO: this is not a problem", line["level"])
			}

			other := tc.act(e)
			other["conversation"] = map[string]any{"id": "a:conversation-2"}
			e.deliver(other)
			if n := tc.runs(e); n != 2 {
				t.Errorf("the same id in another conversation: %d runs, want 2", n)
			}
		})
	}
}

func TestHandler_RunsAnActivityThatCannotBeClaimed(t *testing.T) {
	t.Run("the claim fails", func(t *testing.T) {
		e := newEndpoint(t, nil)
		e.claimErr = errors.New("connection refused")
		e.deliver(e.connector.Message("hi"))
		if len(e.messages) != 1 || len(e.rejected) != 0 {
			t.Errorf("%d messages, rejected %v; want 1 and none", len(e.messages), e.rejected)
		}
		if line := e.logs.only(t, "claim failed"); line["level"] != "ERROR" {
			t.Errorf("level = %v, want ERROR", line["level"])
		}
	})
	t.Run("the activity has no id", func(t *testing.T) {
		e := newEndpoint(t, nil)
		act := e.connector.Message("hi")
		delete(act, "id")
		e.deliver(act)
		e.deliver(act)
		if len(e.messages) != 2 || e.claims != 0 {
			t.Errorf("%d messages and %d claims, want 2 and 0", len(e.messages), e.claims)
		}
	})
	t.Run("there are no claims", func(t *testing.T) {
		e := newEndpoint(t, func(cfg *teamsbot.HandlerConfig) { cfg.Claims = nil })
		e.deliver(e.connector.Message("hi"))
		if len(e.messages) != 1 {
			t.Errorf("%d messages, want 1", len(e.messages))
		}
	})
}

func TestHandler_ServesTheTenantsItWasGiven(t *testing.T) {
	from := func(e *endpoint, tenant string) map[string]any {
		act := e.connector.Message("hi")
		act["id"] = tenant // a claim is by id
		act["channelData"] = map[string]any{"tenant": map[string]any{"id": tenant}}
		return act
	}
	for _, tc := range []struct {
		name    string
		tenants teamsbot.Tenants
		served  int // of tenant-1, TENANT-2 and tenant-3
	}{
		{"one", teamsbot.AllowTenants("tenant-1"), 1},
		{"two, whatever the case, spaces around", teamsbot.AllowTenants("TENANT-1", " tenant-2 "), 2},
		{"any", teamsbot.AnyTenant(), 3},
	} {
		e := newEndpoint(t, func(cfg *teamsbot.HandlerConfig) { cfg.Tenants = tc.tenants })
		for _, tenant := range []string{"tenant-1", "TENANT-2", "tenant-3"} {
			e.deliver(from(e, tenant))
		}
		if len(e.messages) != tc.served {
			t.Errorf("%s: %d served, want %d", tc.name, len(e.messages), tc.served)
		}
	}
}

// Raw is the body byte for byte, spaces and fields this package does not know
// included, so that a stored activity can be replayed.
func TestHandler_GivesTheActivityAsItArrived(t *testing.T) {
	e := newEndpoint(t, nil)
	body := string(fixture(t, "channel-mention"))
	signed := e.connector.Request(json.RawMessage(body))
	r := httptest.NewRequest(http.MethodPost, "/api/messages", strings.NewReader(body))
	r.Header = signed.Header

	e.handler.ServeHTTP(httptest.NewRecorder(), r)

	if len(e.messages) != 1 {
		t.Fatalf("%d messages, want 1", len(e.messages))
	}
	act := e.messages[0]
	if string(act.Raw) != body {
		t.Errorf("Raw = %s\nwant  %s", act.Raw, body)
	}
	if got := act.MessageText(); got != "how many parcels today?" {
		t.Errorf("MessageText() = %q", got)
	}
}

// Teams hangs up on a slow answer, and net/http cancels the request's context
// then. Half a turn is worse than a late one.
func TestHandler_ATurnGoesOnWhenTheConnectorHangsUp(t *testing.T) {
	type key struct{}
	var turnErr error
	var value any
	e := newEndpoint(t, nil)
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "kept"))
	handler, err := teamsbot.NewHandler(teamsbot.HandlerConfig{
		Validator: e.validator(t), Tenants: teamsbot.AnyTenant(),
		OnMessage: func(ctx context.Context, _ *teamsbot.Activity) error {
			cancel()
			turnErr, value = ctx.Err(), ctx.Value(key{})
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	handler.ServeHTTP(httptest.NewRecorder(), e.connector.Request(e.connector.Message("hi")).WithContext(ctx))
	if turnErr != nil || value != "kept" {
		t.Errorf("ctx.Err() = %v, value = %v; want nil and the request's value", turnErr, value)
	}
}

func (e *endpoint) validator(t *testing.T) *teamsbot.Validator {
	t.Helper()
	v, err := teamsbot.NewValidator(testApp, e.connector.Client())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestHandler_AFailedFunctionIsLoggedAndAnswered200(t *testing.T) {
	fail := func(context.Context, *teamsbot.Activity) error { return errors.New("the store is down") }
	e := newEndpoint(t, func(cfg *teamsbot.HandlerConfig) { cfg.OnMessage, cfg.OnBotAdded = fail, fail })
	for name, act := range map[string]map[string]any{"OnMessage": e.connector.Message("hi"), "OnBotAdded": e.install()} {
		act["id"] = name
		if w := e.deliver(act); w.Code != http.StatusOK || w.Body.Len() != 0 {
			t.Errorf("%s: answer = %d %q, want an empty 200", name, w.Code, w.Body)
		}
		if line := e.logs.only(t, name+" failed"); line["level"] != "ERROR" || line["err"] != "the store is down" {
			t.Errorf("%s: line = %v", name, line)
		}
	}
}

func TestHandler_SaysWhatAConversationUpdateDid(t *testing.T) {
	e := newEndpoint(t, nil)
	joined := e.install()
	joined["membersAdded"] = []any{map[string]any{"id": "29:joined", "name": "Bea"}, map[string]any{"id": "29:joined-too"}}
	joined["conversation"] = map[string]any{"id": "19:room", "conversationType": "channel"}

	e.deliver(joined)

	if len(e.added) != 0 || e.claims != 0 {
		t.Errorf("%d greetings and %d claims for somebody else, want none", len(e.added), e.claims)
	}
	line := e.logs.only(t, "conversationUpdate received")
	for key, want := range map[string]any{
		"bot_added": false, "members_added": 2.0, "recipient_known": true, "conversation_type": "channel", "handled": false,
	} {
		if line[key] != want {
			t.Errorf("%s = %v, want %v", key, line[key], want)
		}
	}
	for _, name := range []string{"29:joined", "Bea", "19:room", "28:bot-1", "29:user-1"} {
		if strings.Contains(e.logs.String(), name) {
			t.Errorf("the log names %q:\n%s", name, e.logs)
		}
	}
}

// A bot with no use for a type leaves its function out. Nothing is claimed then.
func TestHandler_ServesNothingItWasNotGiven(t *testing.T) {
	e := newEndpoint(t, func(cfg *teamsbot.HandlerConfig) { cfg.OnMessage, cfg.OnBotAdded, cfg.Actions = nil, nil, nil })
	for kind, act := range e.kinds() {
		if w := e.deliver(act); w.Code != http.StatusOK || w.Body.Len() != 0 {
			t.Errorf("%s: answer = %d %q, want an empty 200", kind, w.Code, w.Body)
		}
	}
	if e.reached() != 0 {
		t.Errorf("%d calls, want none", e.reached())
	}
}

func TestHandler_RefusesARequestThatIsNotADelivery(t *testing.T) {
	e := newEndpoint(t, func(cfg *teamsbot.HandlerConfig) { cfg.MaxBodyBytes = 2000 })
	signed := func(body string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/api/messages", strings.NewReader(body))
		r.Header.Set("Authorization", e.connector.Request(e.connector.Message("hi")).Header.Get("Authorization"))
		return r
	}
	for name, tc := range map[string]struct {
		request *http.Request
		status  int
	}{
		"a GET":                     {httptest.NewRequest(http.MethodGet, "/api/messages", nil), http.StatusMethodNotAllowed},
		"not JSON":                  {signed("hello"), http.StatusBadRequest},
		"not an activity":           {signed(`["message"]`), http.StatusBadRequest},
		"an activity and then more": {signed(`{} {}`), http.StatusBadRequest},
		"nothing":                   {signed(""), http.StatusBadRequest},
		"too much":                  {signed(`{"text":"` + strings.Repeat("a", 2000) + `"}`), http.StatusRequestEntityTooLarge},
		"too much, and not signed":  {httptest.NewRequest(http.MethodPost, "/", strings.NewReader(strings.Repeat("a", 9000))), http.StatusUnauthorized},
		"an activity nobody signed": {httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"type":"message"}`)), http.StatusUnauthorized},
	} {
		w := httptest.NewRecorder()
		e.handler.ServeHTTP(w, tc.request)
		if w.Code != tc.status {
			t.Errorf("%s: status = %d, want %d", name, w.Code, tc.status)
		}
		if tc.status == http.StatusMethodNotAllowed && w.Header().Get("Allow") != "POST" {
			t.Errorf("%s: Allow = %q", name, w.Header().Get("Allow"))
		}
	}
	if e.reached() != 0 {
		t.Errorf("%d calls, want none", e.reached())
	}
}

func TestHandler_Answers503WhenItCannotCheckTheToken(t *testing.T) {
	validator, err := teamsbot.NewValidator(testApp, answering(http.StatusInternalServerError, "").client())
	if err != nil {
		t.Fatal(err)
	}
	validator.Logger, _ = newLogger()
	e := newEndpoint(t, func(cfg *teamsbot.HandlerConfig) { cfg.Validator = validator })
	if w := e.deliver(e.connector.Message("hi")); w.Code != http.StatusServiceUnavailable || e.reached() != 0 {
		t.Errorf("status %d and %d calls, want 503 and none", w.Code, e.reached())
	}
}

func TestNewHandler_RefusesAConfigThatCannotWork(t *testing.T) {
	good := teamsbot.HandlerConfig{Validator: newLogin().validator(t, testApp), Tenants: teamsbot.AnyTenant()}
	if _, err := teamsbot.NewHandler(good); err != nil {
		t.Fatalf("the smallest config was refused: %v", err)
	}
	action := func(context.Context, *teamsbot.Activity, json.RawMessage) (any, error) { return nil, nil }
	for name, change := range map[string]func(cfg *teamsbot.HandlerConfig){
		"no validator":      func(cfg *teamsbot.HandlerConfig) { cfg.Validator = nil },
		"no tenants":        func(cfg *teamsbot.HandlerConfig) { cfg.Tenants = teamsbot.Tenants{} },
		"blank tenants":     func(cfg *teamsbot.HandlerConfig) { cfg.Tenants = teamsbot.AllowTenants("", " ") },
		"a negative limit":  func(cfg *teamsbot.HandlerConfig) { cfg.MaxBodyBytes = -1 },
		"a blank verb":      func(cfg *teamsbot.HandlerConfig) { cfg.Actions = map[string]teamsbot.ActionFunc{" ": action} },
		"a verb without fn": func(cfg *teamsbot.HandlerConfig) { cfg.Actions = map[string]teamsbot.ActionFunc{"x": nil} },
	} {
		cfg := good
		change(&cfg)
		if _, err := teamsbot.NewHandler(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestHandler_SaysWhichFieldItCouldNotRead(t *testing.T) {
	e := newEndpoint(t, nil)
	act := e.connector.Message("hi")
	act["text"] = 7
	if w := e.deliver(act); w.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", w.Code)
	}
	line := e.logs.only(t, "not an activity")
	if reason, _ := line["err"].(string); line["level"] != "WARN" || !strings.Contains(reason, "text") {
		t.Errorf("line = %v, want a warning that names the field", line)
	}
}

// --- Action.Execute ----------------------------------------------------------

func TestHandler_ATapIsAnsweredWithTheActionsCard(t *testing.T) {
	e := newEndpoint(t, nil)
	w := e.deliver(json.RawMessage(fixture(t, "card-execute")))
	const want = `{"statusCode":200,"type":"application/vnd.microsoft.card.adaptive",` +
		`"value":{"body":[{"text":"Thanks","type":"TextBlock"}],"type":"AdaptiveCard","version":"1.5"}}`
	if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusOK || got != want {
		t.Errorf("answer = %d %s\nwant   200 %s", w.Code, got, want)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	if !slices.Equal(e.taps, []string{`{"form_id":7,"question":"size"}`}) {
		t.Errorf("the action was given %v", e.taps)
	}
}

// Teams waits for a body. An empty answer would leave the card spinning, so
// every way a tap can fail is said in the body, and the cause only in the log.
func TestHandler_ATapThatFailsIsAnsweredWithAnError(t *testing.T) {
	long := strings.Repeat("é", 100)
	for _, tc := range []struct {
		name   string
		verb   any
		action teamsbot.ActionFunc
		status int
		code   string
		logged string
	}{
		{"unknown verb", "no.such.verb", nil, 400, "BadRequest", "no.such.verb"},
		{"no verb", nil, nil, 400, "BadRequest", ""},
		{"a verb that is not text", 7, nil, 400, "BadRequest", ""},
		{"a very long verb", long, nil, 400, "BadRequest", strings.Repeat("é", 32)},
		{"an error", "x", func(context.Context, *teamsbot.Activity, json.RawMessage) (any, error) {
			return card("no"), errors.New("SECRET cause")
		}, 500, "InternalServerError", "x"},
		{"no card", "x", func(context.Context, *teamsbot.Activity, json.RawMessage) (any, error) { return nil, nil }, 500, "InternalServerError", "x"},
		{"a nil map", "x", func(context.Context, *teamsbot.Activity, json.RawMessage) (any, error) {
			var none map[string]any
			return none, nil
		}, 500, "InternalServerError", "x"},
		{"a card that is not JSON", "x", func(context.Context, *teamsbot.Activity, json.RawMessage) (any, error) { return make(chan int), nil }, 500, "InternalServerError", "x"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newEndpoint(t, func(cfg *teamsbot.HandlerConfig) {
				if tc.action != nil {
					cfg.Actions = map[string]teamsbot.ActionFunc{"x": tc.action}
				}
			})
			act := e.tap()
			act["value"] = map[string]any{"action": map[string]any{"verb": tc.verb}}
			w := e.deliver(act)

			var got struct {
				StatusCode int
				Type       string
				Value      struct{ Code, Message string }
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatalf("answer %q: %v", w.Body, err)
			}
			if w.Code != http.StatusOK || got.StatusCode != tc.status || got.Type != "application/vnd.microsoft.error" || got.Value.Code != tc.code || got.Value.Message == "" {
				t.Errorf("answer = %d %+v, want 200 with %d %s and a message", w.Code, got, tc.status, tc.code)
			}
			if strings.Contains(w.Body.String(), "SECRET") {
				t.Errorf("the person is shown the cause: %s", w.Body)
			}
			text := "action failed"
			if tc.status == 400 {
				text = "no action for this verb"
			}
			if line := e.logs.only(t, text); line["verb"] != tc.logged {
				t.Errorf("logged verb = %q, want %q", line["verb"], tc.logged)
			}
		})
	}
}

func TestHandler_AnotherInvokeGetsAnEmptyAnswer(t *testing.T) {
	e := newEndpoint(t, nil)
	act := e.tap()
	act["name"] = "composeExtension/query"
	if w := e.deliver(act); w.Code != http.StatusOK || w.Body.Len() != 0 || e.reached() != 0 {
		t.Errorf("answer = %d %q and %d calls, want an empty 200 and none", w.Code, w.Body, e.reached())
	}
}

// The same handler serves many requests at once. Run with -race.
func TestHandler_ServesRequestsConcurrently(t *testing.T) {
	e := newEndpoint(t, nil)
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Go(func() {
			act := e.connector.Message("hi")
			act["id"] = fmt.Sprint("activity-", i)
			e.deliver(act)
		})
	}
	wg.Wait()
	if len(e.messages) != 50 {
		t.Errorf("%d messages, want 50", len(e.messages))
	}
}
