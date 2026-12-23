package teamsbottest_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/Jeckerson/teamsbot"
	"github.com/Jeckerson/teamsbot/teamsbottest"
)

// echo is a bot that repeats what it is told, wired to client as a real one is.
func echo(t *testing.T, app teamsbot.App, client *http.Client, tenants teamsbot.Tenants) http.Handler {
	t.Helper()
	validator, err := teamsbot.NewValidator(app, client)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := teamsbot.NewClientCredentials(app, "secret", client)
	if err != nil {
		t.Fatal(err)
	}
	teams := teamsbot.NewClient(tokens, client)
	h, err := teamsbot.NewHandler(teamsbot.HandlerConfig{
		Validator: validator,
		Tenants:   tenants,
		OnMessage: func(ctx context.Context, act *teamsbot.Activity) error {
			_, err := teams.Send(ctx, act.Ref(), teamsbot.Message{Text: act.MessageText()})
			return err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestConnector_CarriesAConversation(t *testing.T) {
	for _, app := range []teamsbot.App{
		{ID: "app-1", Type: teamsbot.MultiTenant},
		{ID: "app-1", Type: teamsbot.SingleTenant, TenantID: "tenant-9"},
	} {
		tenant := teamsbottest.TenantID
		if app.Type == teamsbot.SingleTenant {
			tenant = app.TenantID
		}
		c := teamsbottest.NewConnector(t, app)
		bot := echo(t, app, c.Client(), teamsbot.AllowTenants(tenant))

		if w := c.Deliver(bot, c.Message("hello")); w.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", app.Type, w.Code)
		}
		sent := c.Sent()
		if len(sent) != 1 || sent[0].Activity["text"] != "hello" {
			t.Errorf("%s: sent %+v, want hello", app.Type, sent)
		}
	}
}

// A bot that trusts one connector refuses another, so a test that passes proves
// that the bot checked the signature.
func TestConnector_IsNotTrustedByAnotherOnesBot(t *testing.T) {
	app := teamsbot.App{ID: "app-1", Type: teamsbot.MultiTenant}
	c, other := teamsbottest.NewConnector(t, app), teamsbottest.NewConnector(t, app)
	bot := echo(t, app, c.Client(), teamsbot.AnyTenant())
	if w := other.Deliver(bot, other.Message("hello")); w.Code != http.StatusUnauthorized || len(c.Sent()) != 0 {
		t.Errorf("status %d and %d sent, want 401 and none", w.Code, len(c.Sent()))
	}
}

func TestConnector_HasNoWayToTheNetwork(t *testing.T) {
	c := teamsbottest.NewConnector(t, teamsbot.App{ID: "app-1", Type: teamsbot.MultiTenant})
	resp, err := c.Client().Get("https://example.com/")
	if err == nil {
		resp.Body.Close()
		t.Error("a request left the test")
	}
}
