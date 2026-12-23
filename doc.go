// Package teamsbot is a small Microsoft Teams bot library for Go. It speaks the
// Bot Connector v3 protocol directly, over net/http.
//
// Inbound, [Handler] is an http.Handler for the bot's messaging endpoint. It
// authenticates each activity with a [Validator], refuses other channels and
// other organisations, and calls your function with a decoded [Activity].
//
// Outbound, [Client] sends messages and Adaptive Cards, replaces a card that was
// already sent, posts to a channel, shows the typing indicator and lists the
// members of a conversation.
//
// [FileFetcher] and [ImageFetcher] download what a person sent to the bot.
//
// # Security
//
// Three rules hold everywhere and have no switch to turn them off:
//
//   - An activity is served only with a token that Microsoft signed for this
//     bot, for this channel and for this reply address.
//   - The bot's own token is sent only to the hosts Microsoft documents for the
//     Bot Connector, over https, and never across a redirect.
//   - Log lines and errors name hosts, activity types and reasons. They never
//     name a person, a conversation or a tenant, and never carry a token or a
//     file's URL.
//
// To test a bot without a Microsoft account, use the teamsbottest package: it
// signs activities with a key of its own and records what the bot sends.
package teamsbot
