package teamsbot_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Jeckerson/teamsbot"
)

func TestClientCredentials_AsksTheRightAuthorityWithTheRightForm(t *testing.T) {
	for _, tc := range []struct {
		app teamsbot.App
		url string
	}{
		{testApp, "https://login.microsoftonline.com/botframework.com/oauth2/v2.0/token"},
		{teamsbot.App{ID: "app-1", Type: teamsbot.SingleTenant, TenantID: "tenant-1"}, "https://login.microsoftonline.com/tenant-1/oauth2/v2.0/token"},
	} {
		var form url.Values
		n := &network{respond: func(r *http.Request) (*http.Response, error) {
			body, _ := io.ReadAll(r.Body)
			form, _ = url.ParseQuery(string(body))
			return response(r, http.StatusOK, `{"access_token":"token-1","expires_in":3600}`), nil
		}}
		p, err := teamsbot.NewClientCredentials(tc.app, "s3cret", n.client())
		if err != nil {
			t.Fatal(err)
		}
		token, err := p.Token(context.Background())
		if err != nil || token != "token-1" {
			t.Fatalf("Token() = %q, %v", token, err)
		}
		r := n.seen()[0]
		if r.Method != http.MethodPost || r.URL.String() != tc.url {
			t.Errorf("%s bot: %s %s, want POST %s", tc.app.Type, r.Method, r.URL, tc.url)
		}
		want := url.Values{
			"grant_type": {"client_credentials"}, "client_id": {"app-1"}, "client_secret": {"s3cret"},
			"scope": {"https://api.botframework.com/.default"},
		}
		if form.Encode() != want.Encode() {
			t.Errorf("form = %v, want %v", form, want)
		}
	}
}

func TestClientCredentials_KeepsATokenUntilJustBeforeItExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n := answering(http.StatusOK, `{"access_token":"token-1","expires_in":3600}`)
		p, err := teamsbot.NewClientCredentials(testApp, "s3cret", n.client())
		if err != nil {
			t.Fatal(err)
		}
		ask := func() int {
			if _, err := p.Token(context.Background()); err != nil {
				t.Fatal(err)
			}
			return len(n.seen())
		}
		ask()
		time.Sleep(58 * time.Minute)
		if got := ask(); got != 1 {
			t.Errorf("%d requests two minutes before the end, want 1", got)
		}
		time.Sleep(time.Minute + time.Second)
		if got := ask(); got != 2 {
			t.Errorf("%d requests in the last minute, want 2", got)
		}
	})
}

func TestClientCredentials_ReportsAFailureAndAsksAgain(t *testing.T) {
	for name, n := range map[string]*network{
		"a refusal":       answering(http.StatusUnauthorized, `{"error":"invalid_client"}`),
		"no token":        answering(http.StatusOK, `{}`),
		"not JSON":        answering(http.StatusOK, `<html>`),
		"no connection":   {respond: func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") }},
		"a redirect away": {respond: func(r *http.Request) (*http.Response, error) { return redirect(r, "https://evil.example/"), nil }},
	} {
		t.Run(name, func(t *testing.T) {
			p, err := teamsbot.NewClientCredentials(testApp, "s3cret", n.client())
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				_, err := p.Token(context.Background())
				if err == nil {
					t.Fatal("no error")
				}
				if strings.Contains(err.Error(), "s3cret") {
					t.Errorf("the error carries the secret: %v", err)
				}
			}
			if len(n.seen()) != 2 {
				t.Errorf("%d requests, want 2: a failure must not be kept", len(n.seen()))
			}
			// A 307 makes Go send the body again, and the body is the secret.
			for _, r := range n.seen() {
				if r.URL.Host != "login.microsoftonline.com" {
					t.Errorf("the client secret was sent to %s", r.URL.Host)
				}
			}
		})
	}
}

func TestNewClientCredentials_RefusesAnEmptySecret(t *testing.T) {
	if _, err := teamsbot.NewClientCredentials(testApp, "", nil); err == nil {
		t.Error("an empty secret was accepted")
	}
}
