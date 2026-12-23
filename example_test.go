package teamsbot_test

import (
	"context"
	"log"
	"net/http"
	"os"

	"github.com/Jeckerson/teamsbot"
)

// A bot that repeats what it is told. The README shows the same code.
func Example() {
	app := teamsbot.App{
		ID:       os.Getenv("TEAMS_APP_ID"),
		Type:     teamsbot.SingleTenant,
		TenantID: os.Getenv("TEAMS_TENANT_ID"),
	}
	validator, err := teamsbot.NewValidator(app, nil)
	if err != nil {
		log.Fatal(err)
	}
	tokens, err := teamsbot.NewClientCredentials(app, os.Getenv("TEAMS_APP_SECRET"), nil)
	if err != nil {
		log.Fatal(err)
	}
	teams := teamsbot.NewClient(tokens, nil)

	bot, err := teamsbot.NewHandler(teamsbot.HandlerConfig{
		Validator: validator,
		Tenants:   teamsbot.AllowTenants(app.TenantID),
		OnMessage: func(ctx context.Context, act *teamsbot.Activity) error {
			_, err := teams.Send(ctx, act.Ref(), teamsbot.Message{Text: "You said: " + act.MessageText()})
			return err
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	http.Handle("/api/messages", bot)
	log.Fatal(http.ListenAndServe(":3978", nil))
}
