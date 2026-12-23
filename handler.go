package teamsbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"strings"
)

// defaultMaxBody is the largest request body accepted when MaxBodyBytes is zero.
// Files are not in the body, so an activity is small.
const defaultMaxBody = 1 << 20

// Claims remembers which activities have already run.
//
// The connector can deliver one activity twice, for example when the first
// answer was slow, and without this the bot does everything twice. Claim returns
// true the first time it sees a pair of conversation and activity, and
// false after that. It has to be atomic, and shared by every instance of the bot: an
// insert into a table with a unique key does both.
//
// The activity is claimed before your function runs, so one that is interrupted
// halfway is not run again.
type Claims interface {
	Claim(ctx context.Context, conversationID, activityID string) (first bool, err error)
}

// HandlerConfig is what a Handler does with the activities it receives.
//
// The functions run before the request is answered. Teams delivers an activity
// again when the answer takes too long, so hand slow work to a goroutine or a
// queue. The context they get keeps the request's values and is not cancelled
// when the connector disconnects.
//
// An error from OnMessage or OnBotAdded is logged, and the request is answered
// 200 all the same: another status would make the connector deliver the activity
// again. Tell the person yourself when something went wrong.
type HandlerConfig struct {
	// Validator authenticates every activity. Required.
	Validator *Validator
	// Tenants are the organisations the bot serves. Required.
	Tenants Tenants

	// OnMessage is called for a message, and for a tap on a card's Action.Submit
	// button: Activity.HasValue tells them apart. nil ignores both.
	OnMessage func(ctx context.Context, act *Activity) error
	// OnBotAdded is called when the bot is added to a conversation, which is the
	// moment to say hello. nil ignores it.
	OnBotAdded func(ctx context.Context, act *Activity) error
	// Actions answers taps on a card's Action.Execute buttons, by verb. With no
	// actions such a tap gets an empty answer.
	Actions map[string]ActionFunc

	// Claims keeps an activity that is delivered twice from running twice. nil
	// runs it every time.
	Claims Claims
	// OnRejected is called when an activity is acknowledged and dropped, for a
	// metric. It may be called from several goroutines at once. nil does nothing.
	OnRejected func(reason Rejection)
	// Logger gets the handler's log lines. nil means slog.Default.
	Logger *slog.Logger
	// MaxBodyBytes is the largest request body. Zero means 1 MiB.
	MaxBodyBytes int64
}

// Handler is the bot's messaging endpoint: the address you enter in Azure as
// "Messaging endpoint", usually ending in /api/messages. Mount it on whatever
// path you chose.
//
// It answers:
//
//   - 405 to anything but a POST;
//   - 401 without a bearer token, or when the token does not prove that the Bot
//     Connector sent the activity;
//   - 403 when the token's key may not sign for the activity's channel, or the
//     activity's reply address is not the Bot Connector;
//   - 413 or 400 when the body is too large or is not an activity;
//   - 503 when Microsoft's signing keys cannot be read;
//   - 200 to everything else, including an activity it drops, because another
//     status would make the connector send it again.
type Handler struct {
	cfg HandlerConfig
}

// NewHandler returns a handler, or an error that says what cfg is missing.
func NewHandler(cfg HandlerConfig) (*Handler, error) {
	if cfg.Validator == nil {
		return nil, errors.New("teamsbot: HandlerConfig.Validator is nil")
	}
	if cfg.Tenants.empty() {
		return nil, errors.New("teamsbot: HandlerConfig.Tenants serves nobody: use AllowTenants with your tenant id, or AnyTenant")
	}
	if cfg.MaxBodyBytes < 0 {
		return nil, errors.New("teamsbot: HandlerConfig.MaxBodyBytes is negative")
	}
	for verb, fn := range cfg.Actions {
		if strings.TrimSpace(verb) == "" || fn == nil {
			return nil, fmt.Errorf("teamsbot: HandlerConfig.Actions[%q] has an empty verb or no function", verb)
		}
	}
	cfg.Actions = maps.Clone(cfg.Actions)
	if cfg.MaxBodyBytes == 0 {
		cfg.MaxBodyBytes = defaultMaxBody
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return &Handler{cfg: cfg}, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	act, status := h.admit(w, r)
	if status != http.StatusOK {
		if status == http.StatusUnauthorized {
			w.Header().Set("WWW-Authenticate", "Bearer")
		}
		http.Error(w, strings.ToLower(http.StatusText(status)), status)
		return
	}
	if act == nil {
		return // dropped, and acknowledged with an empty 200
	}

	// The connector gives up on a slow answer and closes the connection, which
	// cancels r.Context(). The turn must finish even so: half of it may already
	// have been sent or stored.
	h.dispatch(context.WithoutCancel(r.Context()), w, act)
}

// admit reads the activity and decides whether it is served. It returns the
// activity, or nil with the status to answer: 200 for one that is dropped.
//
// Everything that can refuse an activity is here, before any of the caller's
// functions, and applies to every activity type.
func (h *Handler) admit(w http.ResponseWriter, r *http.Request) (*Activity, int) {
	log := h.cfg.Logger

	// Before the body is read, so a stranger without a token costs nothing.
	token := bearerToken(r)
	if token == "" {
		return nil, http.StatusUnauthorized
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.cfg.MaxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			log.Warn("teamsbot: inbound request refused: the body is too large", "limit", tooLarge.Limit)
			return nil, http.StatusRequestEntityTooLarge
		}
		return nil, http.StatusBadRequest
	}
	var act Activity
	if err := json.Unmarshal(raw, &act); err != nil {
		// Said out loud: if Teams changes the type of a field one day, this line is
		// the only sign of the messages that are lost.
		log.Warn("teamsbot: inbound request refused: the body is not an activity", "err", err.Error())
		return nil, http.StatusBadRequest
	}
	act.Raw = raw

	if err := h.cfg.Validator.Validate(r.Context(), token, &act); err != nil {
		switch {
		case errors.Is(err, ErrKeysUnavailable):
			log.Error("teamsbot: inbound activity not checked", "err", err.Error())
			return nil, http.StatusServiceUnavailable
		case errors.Is(err, ErrNotEndorsed):
			log.Warn("teamsbot: inbound activity refused", "err", err.Error(), "type", act.Type)
			return nil, http.StatusForbidden
		default:
			log.Warn("teamsbot: inbound token refused", "err", err.Error())
			return nil, http.StatusUnauthorized
		}
	}

	// The reply address gets the bot's token, and callers store it for later. The
	// token already ties it to Microsoft; this holds even if that ever fails.
	if err := checkConnectorURL(act.ServiceURL); err != nil {
		log.Warn("teamsbot: inbound activity refused: its serviceUrl is not the Bot Connector",
			"service_url_host", hostOf(act.ServiceURL), "type", act.Type)
		return nil, http.StatusForbidden
	}

	// The reason is logged and the tenant is not.
	if reason := h.cfg.Tenants.rejection(&act); reason != "" {
		log.Warn("teamsbot: inbound activity dropped", "reason", string(reason), "type", act.Type)
		h.rejected(reason)
		return nil, http.StatusOK
	}
	return &act, http.StatusOK
}

// dispatch calls the function for an admitted activity and answers the request.
func (h *Handler) dispatch(ctx context.Context, w http.ResponseWriter, act *Activity) {
	switch act.Type {
	case typeMessage:
		if h.cfg.OnMessage != nil && h.claim(ctx, act) {
			h.call(ctx, "OnMessage", h.cfg.OnMessage, act)
		}
	case typeConversationUpdate:
		h.conversationUpdate(ctx, act)
	case typeInvoke:
		h.invoke(ctx, w, act)
	default:
		// Teams sends typing, messageReaction and others.
		h.cfg.Logger.Debug("teamsbot: activity type not served", "type", act.Type)
	}
}

// conversationUpdate calls OnBotAdded when the update added the bot.
//
// It logs either way. Teams sends this once for each installation, so when a
// greeting does not appear, the log has to tell "Teams did not send it" from "it
// was sent and did not match". Counts and flags are enough for that, so no id is
// logged.
func (h *Handler) conversationUpdate(ctx context.Context, act *Activity) {
	added := act.AddsBot()
	h.cfg.Logger.Info("teamsbot: conversationUpdate received",
		"bot_added", added,
		"members_added", len(act.MembersAdded),
		"recipient_known", act.Recipient.ID != "",
		"conversation_type", act.Conversation.Type,
		"handled", added && h.cfg.OnBotAdded != nil)
	if added && h.cfg.OnBotAdded != nil && h.claim(ctx, act) {
		h.call(ctx, "OnBotAdded", h.cfg.OnBotAdded, act)
	}
}

func (h *Handler) call(ctx context.Context, name string, fn func(context.Context, *Activity) error, act *Activity) {
	if err := fn(ctx, act); err != nil {
		h.cfg.Logger.Error("teamsbot: "+name+" failed", "err", err.Error())
	}
}

// claim reports whether act runs: true unless it already did.
//
// When the claim itself fails, the activity runs. Refusing every message while a
// table is unreachable would silence the bot, and running costs at most one
// duplicate.
func (h *Handler) claim(ctx context.Context, act *Activity) bool {
	if h.cfg.Claims == nil || act.ID == "" {
		return true
	}
	first, err := h.cfg.Claims.Claim(ctx, act.Conversation.ID, act.ID)
	if err != nil {
		h.cfg.Logger.Error("teamsbot: claim failed; running the activity without one", "err", err.Error(), "type", act.Type)
		return true
	}
	if !first {
		h.cfg.Logger.Info("teamsbot: activity already received; not run again", "type", act.Type)
		h.rejected(RejectedDuplicate)
	}
	return first
}

func (h *Handler) rejected(reason Rejection) {
	if h.cfg.OnRejected != nil {
		h.cfg.OnRejected(reason)
	}
}

// bearerToken is the token in the Authorization header, or "".
func bearerToken(r *http.Request) string {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}
