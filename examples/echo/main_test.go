package main

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Jeckerson/teamsbot"
	"github.com/Jeckerson/teamsbot/teamsbottest"
)

// How to test a bot: deliver an activity, then look at what was sent.
func TestEcho(t *testing.T) {
	app := teamsbot.App{ID: "app-1", Type: teamsbot.SingleTenant, TenantID: "tenant-1"}
	connector := teamsbottest.NewConnector(t, app)
	bot, err := newBot(app, "secret", connector.Client())
	if err != nil {
		t.Fatal(err)
	}

	added := connector.Message("")
	added["type"], added["membersAdded"] = "conversationUpdate", []any{added["recipient"]}
	for _, activity := range []map[string]any{added, connector.Message("good morning"), connector.Message("card")} {
		if w := connector.Deliver(bot, activity); w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
	}

	sent := connector.Sent()
	if len(sent) != 3 {
		t.Fatalf("sent %d messages, want 3", len(sent))
	}
	if text, _ := sent[0].Activity["text"].(string); !strings.HasPrefix(text, "Hello!") {
		t.Errorf("greeting = %q", text)
	}
	if text := sent[1].Activity["text"]; text != "You said: good morning" {
		t.Errorf("answer = %q", text)
	}
	if sent[2].Activity["attachments"] == nil {
		t.Errorf("no card in %v", sent[2].Activity)
	}

	tap := connector.Message("")
	tap["type"], tap["name"] = "invoke", "adaptiveCard/action"
	tap["value"] = map[string]any{"action": map[string]any{"verb": "count", "data": map[string]any{"count": 1}}}
	if body := connector.Deliver(bot, tap).Body.String(); !strings.Contains(body, "👆👆") || !strings.Contains(body, `"statusCode":200`) {
		t.Errorf("the tap's answer = %s, want a card with two taps", body)
	}
}
