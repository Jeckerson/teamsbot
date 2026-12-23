package teamsbot

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"unicode/utf8"
)

// cardActionName is the name of the invoke a tap on Action.Execute sends.
const cardActionName = "adaptiveCard/action"

// cardErrorType is the type of an answer that says the action failed.
const cardErrorType = "application/vnd.microsoft.error"

// What the person sees on the card when their tap got no answer from the bot.
const (
	unknownVerbMessage = "This action is not available."
	failedVerbMessage  = "This action could not be completed."
)

// maxLoggedVerb bounds the verb in a log line: it comes from the request.
const maxLoggedVerb = 64

// ActionFunc answers a tap on an Action.Execute button with the Adaptive Card
// that replaces the one that was tapped. data is the button's data.
//
// The person is waiting while it runs. An error, or no card, makes Teams show a
// short failure message on the card.
type ActionFunc func(ctx context.Context, act *Activity, data json.RawMessage) (card any, err error)

// cardAnswer is the body Teams reads after an adaptiveCard/action invoke. The
// HTTP status is always 200; the outcome is in here.
type cardAnswer struct {
	StatusCode int    `json:"statusCode"`
	Type       string `json:"type"`
	Value      any    `json:"value"`
}

type cardError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// invoke answers a tap on Action.Execute. Any other invoke gets an empty 200.
func (h *Handler) invoke(ctx context.Context, w http.ResponseWriter, act *Activity) {
	log := h.cfg.Logger
	if act.Name != cardActionName || len(h.cfg.Actions) == 0 {
		log.Debug("teamsbot: invoke not served", "name", truncate(act.Name, maxLoggedVerb))
		return
	}
	if !h.claim(ctx, act) {
		return
	}

	var value struct {
		Action struct {
			Verb string          `json:"verb"`
			Data json.RawMessage `json:"data"`
		} `json:"action"`
	}
	_ = json.Unmarshal(act.Value, &value) // a malformed value has no verb

	verb := truncate(value.Action.Verb, maxLoggedVerb)
	fn, known := h.cfg.Actions[value.Action.Verb]
	if !known {
		log.Warn("teamsbot: no action for this verb", "verb", verb)
		h.answer(w, cardAnswer{
			StatusCode: http.StatusBadRequest, Type: cardErrorType,
			Value: cardError{Code: "BadRequest", Message: unknownVerbMessage},
		})
		return
	}

	card, err := fn(ctx, act, value.Action.Data)
	var encoded []byte
	if err == nil {
		encoded, err = json.Marshal(card)
	}
	if err == nil && string(encoded) == "null" {
		err = errors.New("the action returned no card")
	}
	if err != nil {
		log.Error("teamsbot: action failed", "verb", verb, "err", err.Error())
		h.answer(w, cardAnswer{
			StatusCode: http.StatusInternalServerError, Type: cardErrorType,
			Value: cardError{Code: "InternalServerError", Message: failedVerbMessage},
		})
		return
	}
	h.answer(w, cardAnswer{StatusCode: http.StatusOK, Type: adaptiveCardType, Value: json.RawMessage(encoded)})
}

func (h *Handler) answer(w http.ResponseWriter, body cardAnswer) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := json.NewEncoder(w).Encode(body); err != nil {
		h.cfg.Logger.Warn("teamsbot: the answer to a card action could not be written", "err", err.Error())
	}
}

// truncate cuts s to at most n bytes, between characters.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
