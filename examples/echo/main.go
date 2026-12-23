// Command echo is a small bot that uses most of the library. It says hello when
// it is added, repeats what it is told, and shows a card whose button replaces
// the card.
//
//	TEAMS_APP_ID=... TEAMS_APP_SECRET=... TEAMS_TENANT_ID=... go run ./examples/echo
//
// It listens on port 3978. Teams needs a public https address, so for a first
// try put a tunnel in front of it and enter https://<tunnel>/api/messages as the
// messaging endpoint of your Azure Bot.
package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Jeckerson/teamsbot"
)

func main() {
	app := teamsbot.App{
		ID:       os.Getenv("TEAMS_APP_ID"),
		Type:     teamsbot.SingleTenant,
		TenantID: os.Getenv("TEAMS_TENANT_ID"),
	}
	bot, err := newBot(app, os.Getenv("TEAMS_APP_SECRET"), nil)
	if err != nil {
		slog.Error("start", "err", err)
		os.Exit(1)
	}
	mux := http.NewServeMux()
	mux.Handle("/api/messages", bot)
	server := &http.Server{Addr: ":3978", Handler: mux, ReadTimeout: 30 * time.Second}
	slog.Info("listening", "addr", server.Addr)
	slog.Error("stopped", "err", server.ListenAndServe())
	os.Exit(1)
}

// newBot wires the bot. client is nil in production, and the test's connector in
// a test.
func newBot(app teamsbot.App, secret string, client *http.Client) (http.Handler, error) {
	validator, err := teamsbot.NewValidator(app, client)
	if err != nil {
		return nil, err
	}
	tokens, err := teamsbot.NewClientCredentials(app, secret, client)
	if err != nil {
		return nil, err
	}
	b := &echoBot{teams: teamsbot.NewClient(tokens, client)}
	return teamsbot.NewHandler(teamsbot.HandlerConfig{
		Validator:  validator,
		Tenants:    teamsbot.AllowTenants(app.TenantID),
		OnMessage:  b.onMessage,
		OnBotAdded: b.onBotAdded,
		Actions:    map[string]teamsbot.ActionFunc{"count": b.onCount},
	})
}

type echoBot struct {
	teams *teamsbot.Client
}

func (b *echoBot) onBotAdded(ctx context.Context, act *teamsbot.Activity) error {
	_, err := b.teams.Send(ctx, act.Ref(), teamsbot.Message{Text: `Hello! I repeat what you say. Say "card" to see a card.`})
	return err
}

func (b *echoBot) onMessage(ctx context.Context, act *teamsbot.Activity) error {
	msg := teamsbot.Message{Text: "You said: " + act.MessageText()}
	if strings.EqualFold(act.MessageText(), "card") {
		msg = teamsbot.Message{Card: teamsbot.FullWidth(countCard(0))}
	}
	_, err := b.teams.Send(ctx, act.Ref(), msg)
	return err
}

// onCount answers the card's button with the next card.
func (b *echoBot) onCount(_ context.Context, _ *teamsbot.Activity, data json.RawMessage) (any, error) {
	var tapped struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(data, &tapped); err != nil {
		return nil, err
	}
	return teamsbot.FullWidth(countCard(tapped.Count + 1)), nil
}

func countCard(count int) map[string]any {
	return map[string]any{
		"type": "AdaptiveCard", "version": "1.4",
		"body": []any{
			map[string]any{"type": "TextBlock", "wrap": true, "text": "Taps so far: " + strings.Repeat("👆", count)},
		},
		"actions": []any{
			map[string]any{"type": "Action.Execute", "title": "Tap", "verb": "count", "data": map[string]any{"count": count}},
		},
	}
}
