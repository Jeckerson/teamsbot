# teamsbot

A small Go library for Microsoft Teams bots. It speaks the Bot Connector v3
protocol directly, over `net/http`, and has two dependencies.

Microsoft has no supported bot SDK for Go. This library covers the part that is
easy to get wrong: proving that a message really came from Teams, and never
sending the bot's own token anywhere else.

> The API is not stable before v1.0.0.

## What it does

- **Receives** messages, card taps (`Action.Submit` and `Action.Execute`) and
  installations, through an ordinary `http.Handler`.
- **Checks** every request: signature, issuer, audience, lifetime, the channel
  the key may sign for, the reply address, and which organisation it is from.
- **Sends** text and Adaptive Cards, replaces a card in place, posts to a
  channel, shows the typing indicator, lists the members of a conversation.
- **Downloads** files and pasted images, with a size limit.
- **Tests** without a Microsoft account, with the `teamsbottest` package.

## Install

```
go get github.com/Jeckerson/teamsbot
```

It needs Go 1.26 or later.

## A bot that repeats what you say

```go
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
```

[`examples/echo`](examples/echo) is a complete program with a greeting, a card
and a test.

You need an [Azure Bot][azure-bot] with the Teams channel switched on, and its
messaging endpoint set to `https://<your host>/api/messages`.

[azure-bot]: https://learn.microsoft.com/en-us/azure/bot-service/abs-quickstart

## Common tasks

**Tell a card tap from a typed message.** Both arrive in `OnMessage`:

```go
if act.HasValue() {
	var form struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(act.Value, &form); err != nil {
		return err
	}
	// ...
}
```

**Replace the card that was tapped**, so it cannot be tapped twice:

```go
ref := act.Ref()
err := teams.Update(ctx, ref, ref.ReplyToID, teamsbot.Message{Card: doneCard})
```

**Send a message later.** Store `act.Ref()` as JSON and give it back to the
client. The bot has to be installed in that conversation.

**Take a file.** Set `supportsFiles` in the app's manifest first.

```go
files := teamsbot.FileFetcher{MaxBytes: 10 << 20}
for _, file := range act.Files() {
	data, err := files.Fetch(ctx, file)
	// ...
}
```

`act.Images()` and `ImageFetcher` do the same for images pasted into a message.

**Run each message once.** Teams can deliver an activity twice. Implement
`Claims` on a store that all your instances share:

```sql
INSERT INTO activity (conversation_id, activity_id) VALUES ($1, $2) ON CONFLICT DO NOTHING
```

`Claim` returns true when a row was inserted.

**Do slow work.** Your function runs before the request is answered, and Teams
delivers the activity again when that takes too long. Answer first, then work in
a goroutine or a queue, and send the result with the stored `ConversationRef`.

## Testing your bot

There is no option to switch the token check off, because Microsoft asks for
there to be none, and because such options end up in production. `teamsbottest`
signs activities with its own key instead, so your bot runs its real checks:

```go
connector := teamsbottest.NewConnector(t, app)
bot := newBot(app, connector.Client()) // your own constructor, with the client passed in

connector.Deliver(bot, connector.Message("hello"))

if got := connector.Sent()[0].Activity["text"]; got != "You said: hello" {
	t.Errorf("answer = %q", got)
}
```

## Security

- **The signing key has to be endorsed for Teams.** The Bot Framework signs for
  many channels. A valid signature alone does not prove that a message came from
  Teams, and Microsoft requires this check.
- **The token's reply address has to match the activity's.** Otherwise a genuine
  token could be replayed with another address, and the bot would send its own
  token there.
- **The bot's token goes only to the hosts Microsoft documents**, over https, and
  never across a redirect.
- **You say which organisations are served.** There is no default, and a handler
  without any is refused when you create it.
- **Logs and errors do not name people**, conversations or tenants, and never
  carry a token or a file's address.

`Activity`, `ConversationRef` and `Member` do hold personal data. What you log and
store of them is up to you.

To report a vulnerability, see [SECURITY.md](SECURITY.md).

## What it does not do

- Other channels than Teams, and other clouds than the public one and GCC. GCC
  High and DoD use another login and another token issuer.
- Managed identities and certificates. Implement `TokenProvider` to use one.
- Retries. A `StatusError` carries the status and Microsoft's `Retry-After`, and
  only you know whether sending twice is acceptable.
- Conversation state, dialogs, message extensions, meetings and single sign-on.
- Starting a conversation with somebody who has never had the bot installed.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). The library is maintained in spare time
and comes without a promise of support.

## License

[Apache License 2.0](LICENSE).

This project is not affiliated with Microsoft. Microsoft Teams, Azure and Entra
are trademarks of the Microsoft group of companies.
