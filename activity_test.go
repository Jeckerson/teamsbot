package teamsbot_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/Jeckerson/teamsbot"
)

var update = flag.Bool("update", false, "rewrite testdata/activities.golden from what the package decodes now")

// What the package reads from each activity in testdata is pinned in one file,
// so a change to the decoder shows up as a change to that file.
func TestActivity_DecodesEveryFixtureAsPinned(t *testing.T) {
	type decoded struct {
		Fixture string
		Type    string
		Ref     teamsbot.ConversationRef
		Text    string          `json:",omitempty"`
		Value   json.RawMessage `json:",omitempty"`
		Files   []teamsbot.File
		Images  []teamsbot.Image
		Links   []string
	}
	paths, err := filepath.Glob(filepath.Join("testdata", "activities", "*.json"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no fixtures (%v)", err)
	}
	var got []decoded
	for _, p := range paths {
		body, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		act := decode(t, body)
		got = append(got, decoded{
			Fixture: filepath.Base(p), Type: act.Type, Ref: act.Ref(), Text: act.MessageText(),
			Value: act.Value, Files: act.Files(), Images: act.Images(), Links: act.HTMLLinks(),
		})
	}

	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(got); err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "activities.golden")
	if *update {
		if err := os.WriteFile(golden, out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), want) {
		t.Errorf("the decoded activities changed; if that is intended, run go test -run Pinned -update .\ngot:\n%s", out.String())
	}
}

func mention(id, text string) map[string]any {
	return map[string]any{"type": "mention", "text": text, "mentioned": map[string]any{"id": id}}
}

func TestActivity_MessageText(t *testing.T) {
	const bot = "28:bot-1"
	for _, tc := range []struct {
		name      string
		recipient string
		text      string
		entities  []any
		want      string
	}{
		{"the bot's mention is removed", bot, "<at>Echo</at> help", []any{mention(bot, "<at>Echo</at>")}, "help"},
		{"every mention of the bot is removed", bot, "<at>Echo</at> ask <at>Echo</at>",
			[]any{mention(bot, "<at>Echo</at>"), mention(bot, "<at>Echo</at>")}, "ask"},
		{"a colleague's mention stays", bot, "<at>Bo</at> can you look?", []any{mention("29:user-2", "<at>Bo</at>")}, "<at>Bo</at> can you look?"},
		{"only a mention is an empty message", bot, "<at>Echo</at>", []any{mention(bot, "<at>Echo</at>")}, ""},
		{"without a mention nothing changes, spaces included", bot, "  hello  ", nil, "  hello  "},
		{"markup that no entity names is somebody's words", bot, "<at>Echo</at> help", nil, "<at>Echo</at> help"},
		{"an entity without text removes nothing", bot, "help", []any{mention(bot, "")}, "help"},
		{"without a recipient nobody knows who the bot is", "", "<at>Echo</at> help", []any{mention("", "<at>Echo</at>")}, "<at>Echo</at> help"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			act := decodeMap(t, map[string]any{"text": tc.text, "recipient": map[string]any{"id": tc.recipient}, "entities": tc.entities})
			if got := act.MessageText(); got != tc.want {
				t.Errorf("MessageText() = %q, want %q", got, tc.want)
			}
			if act.Text != tc.text {
				t.Errorf("Text = %q, want it as it was sent", act.Text)
			}
		})
	}
}

func TestActivity_HasValue(t *testing.T) {
	for body, want := range map[string]bool{
		`{"value":{"action":"confirm"}}`: true,
		`{"value":"yes"}`:                true,
		`{"value":{}}`:                   true,
		`{"value":null}`:                 false,
		`{}`:                             false,
	} {
		if got := decode(t, []byte(body)).HasValue(); got != want {
			t.Errorf("%s: HasValue() = %v, want %v", body, got, want)
		}
	}
}

func TestActivity_AddsBot(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"the bot among others", `{"recipient":{"id":"28:bot-1"},"membersAdded":[{"id":"29:user-1"},{"id":"28:bot-1"}]}`, true},
		{"somebody else", `{"recipient":{"id":"28:bot-1"},"membersAdded":[{"id":"29:user-1"}]}`, false},
		{"nobody", `{"recipient":{"id":"28:bot-1"}}`, false},
		{"no recipient and a member without an id", `{"recipient":{"name":"Echo"},"membersAdded":[{"name":"Bea"}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := decode(t, []byte(tc.body)).AddsBot(); got != tc.want {
				t.Errorf("AddsBot() = %v, want %v", got, tc.want)
			}
		})
	}
}

// Only a personal chat is private. Everything else, a missing type included, may
// be a room.
func TestConversationRef_IsPrivateChat(t *testing.T) {
	for typ, want := range map[string]bool{
		"personal": true, "groupChat": false, "channel": false, "": false, "Personal": false, "something new": false,
	} {
		if got := (teamsbot.ConversationRef{ConversationType: typ}).IsPrivateChat(); got != want {
			t.Errorf("type %q: IsPrivateChat() = %v, want %v", typ, got, want)
		}
	}
}

// People store a reference to send to it later, so its JSON names are part of
// the API.
func TestConversationRef_KeepsItsJSONNames(t *testing.T) {
	ref := decode(t, fixture(t, "card-submit")).Ref()
	got, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"channelId":"msteams","serviceUrl":"https://smba.trafficmanager.net/amer/","conversationId":"a:conversation-1",` +
		`"conversationType":"personal","tenantId":"tenant-1","activityId":"1700000000003","replyToId":"1690000000000",` +
		`"userId":"29:user-1","userName":"Ada","userAadObjectId":"00000000-0000-0000-0000-0000000000a1"}`
	if string(got) != want {
		t.Errorf("JSON = %s\nwant   %s", got, want)
	}
	var back teamsbot.ConversationRef
	if err := json.Unmarshal(got, &back); err != nil || back != ref {
		t.Errorf("read back %+v (%v), want %+v", back, err, ref)
	}
}
