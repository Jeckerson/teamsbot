package teamsbot_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Jeckerson/teamsbot"
	"github.com/Jeckerson/teamsbot/teamsbottest"
)

var ctx = context.Background()

// newClient is a client and the connector it talks to.
func newClient(t *testing.T) (*teamsbot.Client, *teamsbottest.Connector) {
	t.Helper()
	c := teamsbottest.NewConnector(t, testApp)
	tokens, err := teamsbot.NewClientCredentials(testApp, "s3cret", c.Client())
	if err != nil {
		t.Fatal(err)
	}
	return teamsbot.NewClient(tokens, c.Client()), c
}

func personalRef() teamsbot.ConversationRef {
	return teamsbot.ConversationRef{
		ChannelID: teamsbot.ChannelIDTeams, ServiceURL: emea,
		ConversationID: "a:conversation-1", ConversationType: teamsbot.ConversationTypePersonal,
	}
}

func card(text string) map[string]any {
	return map[string]any{"type": "AdaptiveCard", "version": "1.5", "body": []any{map[string]any{"type": "TextBlock", "text": text}}}
}

func TestClient_SendsWhatWasAsked(t *testing.T) {
	const conversation = "/emea/v3/conversations/a:conversation-1/activities"
	attachment := []any{map[string]any{"contentType": "application/vnd.microsoft.card.adaptive", "content": card("Hi")}}

	for _, tc := range []struct {
		name string
		call func(c *teamsbot.Client) (string, error)
		want teamsbottest.Sent
		id   string
	}{
		{"text", func(c *teamsbot.Client) (string, error) {
			return c.Send(ctx, personalRef(), teamsbot.Message{Text: "hello"})
		}, teamsbottest.Sent{Method: "POST", Path: conversation, Activity: map[string]any{"type": "message", "text": "hello"}}, "message-1"},
		{"a card", func(c *teamsbot.Client) (string, error) {
			return c.Send(ctx, personalRef(), teamsbot.Message{Card: card("Hi")})
		}, teamsbottest.Sent{Method: "POST", Path: conversation, Activity: map[string]any{"type": "message", "attachments": attachment}}, "message-1"},
		{"text and a card made of raw JSON", func(c *teamsbot.Client) (string, error) {
			raw, _ := json.Marshal(card("Hi"))
			return c.Send(ctx, personalRef(), teamsbot.Message{Text: "hello", Card: json.RawMessage(raw)})
		}, teamsbottest.Sent{Method: "POST", Path: conversation, Activity: map[string]any{"type": "message", "text": "hello", "attachments": attachment}}, "message-1"},
		{"an update", func(c *teamsbot.Client) (string, error) {
			return "", c.Update(ctx, personalRef(), "1690000000000", teamsbot.Message{Card: card("Hi")})
		}, teamsbottest.Sent{Method: "PUT", Path: conversation + "/1690000000000", Activity: map[string]any{"type": "message", "id": "1690000000000", "attachments": attachment}}, ""},
		{"typing", func(c *teamsbot.Client) (string, error) {
			return "", c.SendTyping(ctx, personalRef())
		}, teamsbottest.Sent{Method: "POST", Path: conversation, Activity: map[string]any{"type": "typing"}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, connector := newClient(t)
			id, err := tc.call(client)
			if err != nil {
				t.Fatal(err)
			}
			if id != tc.id {
				t.Errorf("id = %q, want %q", id, tc.id)
			}
			sent := connector.Sent()
			if len(sent) != 1 {
				t.Fatalf("%d requests, want 1", len(sent))
			}
			got := sent[0]
			if got.Method != tc.want.Method || got.Path != tc.want.Path {
				t.Errorf("sent %s %s, want %s %s", got.Method, got.Path, tc.want.Method, tc.want.Path)
			}
			if !reflect.DeepEqual(got.Activity, tc.want.Activity) {
				t.Errorf("activity = %v\nwant       %v", got.Activity, tc.want.Activity)
			}
			if auth := got.Header.Get("Authorization"); auth != "Bearer "+teamsbottest.BotToken {
				t.Errorf("Authorization = %q, want the bot's token", auth)
			}
		})
	}
}

// Send answers in the thread a message came from. Post starts a new one.
func TestClient_PostIgnoresTheThreadThatSendKeeps(t *testing.T) {
	client, connector := newClient(t)
	ref := personalRef()
	ref.ConversationType = teamsbot.ConversationTypeChannel
	ref.ConversationID = "19:channel-1@thread.tacv2;messageid=1700000000000"

	if _, err := client.Send(ctx, ref, teamsbot.Message{Text: "in the thread"}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Post(ctx, ref, teamsbot.Message{Text: "a new post"}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/emea/v3/conversations/19:channel-1@thread.tacv2%3Bmessageid=1700000000000/activities",
		"/emea/v3/conversations/19:channel-1@thread.tacv2/activities",
	}
	for i, sent := range connector.Sent() {
		if sent.Path != want[i] {
			t.Errorf("request %d went to %s, want %s", i+1, sent.Path, want[i])
		}
	}
}

// Ids come from an activity or a database. Each is one segment of the path,
// whatever is in it, so it cannot reach another resource.
func TestClient_AnIDCannotChangeTheAddress(t *testing.T) {
	client, connector := newClient(t)
	ref := personalRef()
	ref.ConversationID = "a/../b?x=1#y"
	if err := client.Update(ctx, ref, "1/2?z", teamsbot.Message{Text: "x"}); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Members(ctx, ref, 1); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/emea/v3/conversations/a%2F..%2Fb%3Fx=1%23y/activities/1%2F2%3Fz",
		"/emea/v3/conversations/a%2F..%2Fb%3Fx=1%23y/pagedmembers",
	}
	for i, sent := range connector.Sent() {
		if sent.Path != want[i] {
			t.Errorf("request %d went to %s, want %s", i+1, sent.Path, want[i])
		}
	}
}

func TestClient_SendsNothingWhenThereIsNothingToSend(t *testing.T) {
	client, connector := newClient(t)
	if _, err := client.Send(ctx, personalRef(), teamsbot.Message{}); err == nil {
		t.Error("Send accepted an empty message")
	}
	if err := client.Update(ctx, personalRef(), "", teamsbot.Message{Text: "x"}); err == nil {
		t.Error("Update accepted an empty id")
	}
	if err := client.Update(ctx, personalRef(), "1", teamsbot.Message{}); err == nil {
		t.Error("Update accepted an empty message")
	}
	if n := len(connector.Sent()); n != 0 {
		t.Errorf("%d requests were sent", n)
	}
}

// tokenCounter gives a token and counts how often it was asked.
type tokenCounter struct{ asked atomic.Int32 }

func (c *tokenCounter) Token(context.Context) (string, error) {
	c.asked.Add(1)
	return "SECRET-BOT-TOKEN", nil
}

// The addresses a forged activity would name. The ones that look right are the
// reason the check parses the URL.
var foreignAddresses = []string{
	"https://evil.example/",
	"https://smba.trafficmanager.net.evil.example/emea/",
	"https://evil.example/smba.trafficmanager.net/",
	"https://smba.trafficmanager.net@evil.example/emea/",
	"https://user@smba.trafficmanager.net/emea/",
	"https://smba.trafficmanager.net:8443/emea/",
	"http://smba.trafficmanager.net/emea/",
	"https://smba.infra.gov.teams.microsoft.us/teams", // GCC High is not supported
	"https://trafficmanager.net/",
	"//smba.trafficmanager.net/emea/",
	"http://127.0.0.1:3978",
	"::not a url",
	"",
}

// The token is the bot's whole identity to Teams. For another address nothing is
// sent, and no token is even asked for.
func TestClient_NeverSendsTheTokenToAnotherAddress(t *testing.T) {
	n, tokens := answering(http.StatusOK, "{}"), &tokenCounter{}
	client := teamsbot.NewClient(tokens, n.client())
	noConversation := personalRef()
	noConversation.ConversationID = ""

	refs := []teamsbot.ConversationRef{noConversation}
	for _, address := range foreignAddresses {
		ref := personalRef()
		ref.ServiceURL = address
		refs = append(refs, ref)
	}
	for _, ref := range refs {
		for name, call := range map[string]func() error{
			"Send":       func() error { _, err := client.Send(ctx, ref, teamsbot.Message{Text: "x"}); return err },
			"Post":       func() error { _, err := client.Post(ctx, ref, teamsbot.Message{Text: "x"}); return err },
			"Update":     func() error { return client.Update(ctx, ref, "1", teamsbot.Message{Text: "x"}) },
			"SendTyping": func() error { return client.SendTyping(ctx, ref) },
			"Members":    func() error { _, err := client.Members(ctx, ref, 1); return err },
		} {
			if err := call(); !errors.Is(err, teamsbot.ErrAddressRefused) {
				t.Errorf("%s to %q: err = %v, want ErrAddressRefused", name, ref.ServiceURL, err)
			}
		}
	}
	if len(n.seen()) != 0 || tokens.asked.Load() != 0 {
		t.Errorf("%d requests and %d tokens, want none", len(n.seen()), tokens.asked.Load())
	}
}

// The control for the test above.
func TestClient_SendsToEveryAddressTeamsUses(t *testing.T) {
	for _, address := range []string{
		"https://smba.trafficmanager.net/emea/", "https://smba.trafficmanager.net/amer", "https://smba.trafficmanager.net/teams/",
		"https://SMBA.TrafficManager.NET/emea/", "https://smba.infra.gcc.teams.microsoft.com/teams",
	} {
		n := answering(http.StatusOK, "{}")
		ref := personalRef()
		ref.ServiceURL = address
		if err := teamsbot.NewClient(&tokenCounter{}, n.client()).SendTyping(ctx, ref); err != nil {
			t.Errorf("%s: %v", address, err)
			continue
		}
		if path := n.seen()[0].URL.Path; strings.Contains(path, "//") {
			t.Errorf("%s: the path %s has a double slash", address, path)
		}
	}
}

func TestClient_DoesNotFollowARedirect(t *testing.T) {
	for _, to := range []string{"https://evil.example/", "https://smba.trafficmanager.net/elsewhere"} {
		n := &network{respond: func(r *http.Request) (*http.Response, error) { return redirect(r, to), nil }}
		_, err := teamsbot.NewClient(&tokenCounter{}, n.client()).Send(ctx, personalRef(), teamsbot.Message{Text: "x"})
		var status *teamsbot.StatusError
		if !errors.As(err, &status) || status.StatusCode != http.StatusTemporaryRedirect {
			t.Errorf("redirect to %s: err = %v, want a StatusError with 307", to, err)
		}
		if len(n.seen()) != 1 {
			t.Errorf("redirect to %s: %d requests, want 1", to, len(n.seen()))
		}
	}
}

// What a caller needs to decide whether to try again.
func TestClient_ReportsARefusal(t *testing.T) {
	client, connector := newClient(t)
	connector.Respond = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"error":{"code":"TooManyRequests"}}`+strings.Repeat(" ", 5000))
	}
	id, err := client.Send(ctx, personalRef(), teamsbot.Message{Text: "x"})
	var status *teamsbot.StatusError
	if !errors.As(err, &status) || id != "" {
		t.Fatalf("Send() = %q, %v; want no id and a StatusError", id, err)
	}
	if status.StatusCode != http.StatusTooManyRequests || status.RetryAfter != 7*time.Second || !strings.Contains(status.Body, "TooManyRequests") {
		t.Errorf("got %+v", status)
	}
	if len(status.Body) > 512 {
		t.Errorf("kept %d bytes of the answer", len(status.Body))
	}
}

// A message that went out is not an error, or the caller would send it again.
func TestClient_AnAnswerWithoutAnIDIsStillSent(t *testing.T) {
	for _, body := range []string{"", "{}", "<html>"} {
		client, connector := newClient(t)
		connector.Respond = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, body)
		}
		if id, err := client.Send(ctx, personalRef(), teamsbot.Message{Text: "x"}); err != nil || id != "" {
			t.Errorf("answer %q: Send() = %q, %v; want no id and no error", body, id, err)
		}
	}
}

// net/http puts the URL in its errors, and the URL names the conversation.
func TestClient_NoErrorNamesTheConversation(t *testing.T) {
	n := &network{respond: func(*http.Request) (*http.Response, error) { return nil, errors.New("connection reset by peer") }}
	client := teamsbot.NewClient(&tokenCounter{}, n.client())
	_, sendErr := client.Send(ctx, personalRef(), teamsbot.Message{Text: "x"})
	_, membersErr := client.Members(ctx, personalRef(), 1)
	for _, err := range []error{sendErr, membersErr} {
		if err == nil || !strings.Contains(err.Error(), "connection reset by peer") {
			t.Errorf("err = %v, want the cause", err)
			continue
		}
		for _, secret := range []string{"conversation-1", "SECRET-BOT-TOKEN"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("err = %v, which carries %q", err, secret)
			}
		}
	}
}

// roster answers pagedmembers from a list of pages. The token of a page is the
// number of the next one, so a client that ignores it asks for the first forever.
func roster(pages ...[]string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page := 0
		fmt.Sscanf(r.URL.Query().Get("continuationToken"), "page-%d", &page)
		members := []any{}
		for _, id := range pages[page] {
			members = append(members, map[string]any{
				"id": id, "name": "Name " + id, "aadObjectId": "aad-" + id, "email": id + "@corp.example", "userPrincipalName": "upn-" + id,
			})
		}
		answer := map[string]any{"members": members}
		if page+1 < len(pages) {
			answer["continuationToken"] = fmt.Sprintf("page-%d", page+1)
		}
		_ = json.NewEncoder(w).Encode(answer)
	}
}

func TestClient_Members(t *testing.T) {
	for _, tc := range []struct {
		name  string
		pages [][]string
		limit int
		want  []string
		err   error
		reads int
	}{
		{"one page", [][]string{{"a", "b"}}, 10, []string{"a", "b"}, nil, 1},
		{"several pages, in order", [][]string{{"a", "b"}, {"c"}, {"d"}}, 10, []string{"a", "b", "c", "d"}, nil, 3},
		{"exactly the limit", [][]string{{"a", "b"}}, 2, []string{"a", "b"}, nil, 1},
		{"more on the same page", [][]string{{"a", "b", "c"}}, 2, []string{"a", "b"}, teamsbot.ErrMoreMembers, 1},
		{"more on the next page, which is not read", [][]string{{"a", "b"}, {"c"}}, 2, []string{"a", "b"}, teamsbot.ErrMoreMembers, 1},
		{"an empty page in between", [][]string{{"a"}, {}, {"b"}}, 10, []string{"a", "b"}, nil, 3},
		{"nobody", [][]string{{}}, 10, nil, nil, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, connector := newClient(t)
			connector.Respond = roster(tc.pages...)
			members, err := client.Members(ctx, personalRef(), tc.limit)
			if !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			var ids []string
			for _, m := range members {
				ids = append(ids, m.UserID)
			}
			if !slices.Equal(ids, tc.want) {
				t.Errorf("members = %v, want %v", ids, tc.want)
			}
			sent := connector.Sent()
			if len(sent) != tc.reads {
				t.Errorf("%d requests, want %d", len(sent), tc.reads)
			}
			if first := sent[0]; first.Method != "GET" || first.Path != "/emea/v3/conversations/a:conversation-1/pagedmembers" || first.Query != "pageSize=200" {
				t.Errorf("the first request is %s %s?%s", first.Method, first.Path, first.Query)
			}
		})
	}
}

func TestClient_MembersCarriesWhatTeamsReports(t *testing.T) {
	client, connector := newClient(t)
	connector.Respond = roster([]string{"a"})
	got, err := client.Members(ctx, personalRef(), 1)
	want := teamsbot.Member{UserID: "a", Name: "Name a", AADObjectID: "aad-a", Email: "a@corp.example", UserPrincipalName: "upn-a"}
	if err != nil || len(got) != 1 || got[0] != want {
		t.Errorf("Members() = %+v, %v; want %+v", got, err, want)
	}
}

// Whether there is another page is the connector's word, so a list that never
// ends has to be stopped here.
func TestClient_MembersStopsWhenTheListGoesNowhere(t *testing.T) {
	client, connector := newClient(t)
	connector.Respond = func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"continuationToken":"again","members":[]}`)
	}
	if _, err := client.Members(ctx, personalRef(), 10); err == nil {
		t.Error("no error for a list that never ends")
	}
}

func TestClient_MembersReportsAFailure(t *testing.T) {
	client, connector := newClient(t)
	connector.Respond = func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"error":{"code":"BotNotInConversationRoster"}}`, http.StatusForbidden)
	}
	_, err := client.Members(ctx, personalRef(), 10)
	var status *teamsbot.StatusError
	if !errors.As(err, &status) || !strings.Contains(err.Error(), "BotNotInConversationRoster") {
		t.Errorf("err = %v, want the connector's reason", err)
	}
	connector.Respond = func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "<html>") }
	if _, err := client.Members(ctx, personalRef(), 10); err == nil {
		t.Error("an answer that is not a list was read as an empty one")
	}
	if _, err := client.Members(ctx, personalRef(), 0); err == nil {
		t.Error("a limit of zero was accepted")
	}
}

func TestFullWidth(t *testing.T) {
	entities := []any{"mention"}
	own := map[string]any{"entities": entities}
	in := map[string]any{"type": "AdaptiveCard", "msteams": own}

	got := teamsbot.FullWidth(in)

	want := map[string]any{"type": "AdaptiveCard", "msteams": map[string]any{"width": "Full", "entities": entities}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("FullWidth() = %v, want %v", got, want)
	}
	if len(own) != 1 {
		t.Errorf("the caller's card was changed: %v", in)
	}
	if got := teamsbot.FullWidth(card("Hi")); !reflect.DeepEqual(got["msteams"], map[string]any{"width": "Full"}) {
		t.Errorf("without msteams: %v", got)
	}
	if got := teamsbot.FullWidth(nil); got["msteams"] == nil {
		t.Errorf("nil card: %v", got)
	}
}

func TestTabLink(t *testing.T) {
	for _, tc := range []struct{ app, entity, want string }{
		{"00000000-0000-0000-0000-000000000001", "home", "https://teams.microsoft.com/l/entity/00000000-0000-0000-0000-000000000001/home"},
		{"a/b", "c d", "https://teams.microsoft.com/l/entity/a%2Fb/c%20d"},
		{"", "home", ""},
		{"app-1", "", ""},
	} {
		if got := teamsbot.TabLink(tc.app, tc.entity); got != tc.want {
			t.Errorf("TabLink(%q, %q) = %q, want %q", tc.app, tc.entity, got, tc.want)
		}
	}
}

func TestMessageLink(t *testing.T) {
	post := teamsbot.ConversationRef{
		ChannelID: teamsbot.ChannelIDTeams, ConversationType: teamsbot.ConversationTypeChannel,
		ConversationID: "19:channel-1@thread.tacv2", TenantID: "tenant-1",
	}
	change := func(f func(*teamsbot.ConversationRef)) teamsbot.ConversationRef { ref := post; f(&ref); return ref }
	const channel = "https://teams.microsoft.com/l/message/19:channel-1@thread.tacv2/"

	for _, tc := range []struct {
		name string
		ref  teamsbot.ConversationRef
		id   string
		want string
	}{
		{"a post", post, "1700000000000", channel + "1700000000000?parentMessageId=1700000000000&tenantId=tenant-1"},
		{"a ref taken from a thread", change(func(r *teamsbot.ConversationRef) { r.ConversationID += ";messageid=1" }), "1700000000000",
			channel + "1700000000000?parentMessageId=1700000000000&tenantId=tenant-1"},
		{"no tenant", change(func(r *teamsbot.ConversationRef) { r.TenantID = "" }), "17", channel + "17?parentMessageId=17"},
		{"an id with other characters", post, "1/2?x", channel + "1%2F2%3Fx?parentMessageId=1%2F2%3Fx&tenantId=tenant-1"},
		{"no id", post, "", ""},
		{"a chat", change(func(r *teamsbot.ConversationRef) { r.ConversationType = "personal" }), "17", ""},
		{"not Teams", change(func(r *teamsbot.ConversationRef) { r.ChannelID = "webchat" }), "17", ""},
	} {
		if got := teamsbot.MessageLink(tc.ref, tc.id); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
