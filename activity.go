package teamsbot

import (
	"bytes"
	"encoding/json"
	"strings"
)

// The activity types the handler serves.
const (
	typeMessage            = "message"
	typeConversationUpdate = "conversationUpdate"
	typeInvoke             = "invoke"
)

// Activity is one inbound activity. It models the parts of the Bot Framework
// schema that most bots need; everything Teams sent is in Raw.
type Activity struct {
	Type         string              `json:"type"`
	Name         string              `json:"name"` // set on an invoke
	ID           string              `json:"id"`
	ReplyToID    string              `json:"replyToId"`
	ServiceURL   string              `json:"serviceUrl"`
	ChannelID    string              `json:"channelId"`
	From         ChannelAccount      `json:"from"`
	Recipient    ChannelAccount      `json:"recipient"` // the bot
	Conversation ConversationAccount `json:"conversation"`
	ChannelData  ChannelData         `json:"channelData"`
	MembersAdded []ChannelAccount    `json:"membersAdded"`
	Entities     []Entity            `json:"entities"`
	Attachments  []Attachment        `json:"attachments"`

	// Text is the message as Teams sent it, with the bot's own @mention still in
	// it. MessageText is usually what you want.
	Text string `json:"text"`

	// Value is the data of a tapped card button (Action.Submit), or an invoke's
	// argument. It is usually a JSON object, but some buttons send a string, so
	// it is left for you to decode. See HasValue.
	Value json.RawMessage `json:"value"`

	// Raw is the request body exactly as it arrived. The handler sets it.
	Raw json.RawMessage `json:"-"`
}

// ChannelAccount is a person or a bot.
type ChannelAccount struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// AADObjectID is the person's Microsoft Entra object id. Teams leaves it out
	// for bots and system activities, so an empty value is normal.
	AADObjectID string `json:"aadObjectId"`
	// Email and UserPrincipalName come with a member of a roster, and not with
	// the sender of an activity.
	Email             string `json:"email"`
	UserPrincipalName string `json:"userPrincipalName"`
}

// ConversationAccount is the conversation an activity belongs to.
type ConversationAccount struct {
	ID   string `json:"id"`
	Type string `json:"conversationType"`
}

// ChannelData is the part of the Teams-specific data that is read here.
type ChannelData struct {
	Tenant struct {
		ID string `json:"id"`
	} `json:"tenant"`
}

// Entity is one item of an activity's entities. Only mentions are modelled,
// because they are the only kind that changes what the text says.
type Entity struct {
	Type      string         `json:"type"`
	Text      string         `json:"text"` // the exact part of Activity.Text this mention is
	Mentioned ChannelAccount `json:"mentioned"`
}

// Ref is where a reply to this activity goes.
func (a *Activity) Ref() ConversationRef {
	return ConversationRef{
		ChannelID:        a.ChannelID,
		ServiceURL:       a.ServiceURL,
		ConversationID:   a.Conversation.ID,
		ConversationType: a.Conversation.Type,
		TenantID:         a.ChannelData.Tenant.ID,
		ActivityID:       a.ID,
		ReplyToID:        a.ReplyToID,
		UserID:           a.From.ID,
		UserName:         a.From.Name,
		UserAADID:        a.From.AADObjectID,
	}
}

// HasValue reports whether the activity carries a value, which is how a message
// from a tapped card button differs from a typed one. A JSON null is no value.
func (a *Activity) HasValue() bool {
	return len(a.Value) > 0 && !bytes.Equal(a.Value, []byte("null"))
}

// AddsBot reports whether this conversationUpdate added the bot itself.
func (a *Activity) AddsBot() bool {
	// Without a recipient there is no saying who the bot is, and an added member
	// whose id is also missing would match the empty string.
	if a.Recipient.ID == "" {
		return false
	}
	for _, m := range a.MembersAdded {
		if m.ID == a.Recipient.ID {
			return true
		}
	}
	return false
}

// MessageText is Text without the bot's own @mention.
//
// In a channel or a group chat people must mention the bot to reach it, and
// Teams delivers the mention inside the text: "<at>Echo</at> help". That breaks
// anything that compares the whole message with a command.
//
// The entities say which part of the text is a mention and of whom, so only
// those exact parts are removed, and only when they name the bot. A mention of a
// colleague stays. Nothing is guessed from the look of the text: guessing wrong
// would delete words somebody typed. When there is nothing to remove, the text
// comes back unchanged, spaces included.
func (a *Activity) MessageText() string {
	if a.Recipient.ID == "" {
		return a.Text
	}
	out, stripped := a.Text, false
	for _, e := range a.Entities {
		if !strings.EqualFold(e.Type, "mention") || e.Mentioned.ID != a.Recipient.ID {
			continue
		}
		if e.Text == "" || !strings.Contains(out, e.Text) {
			continue
		}
		// One occurrence for each entity: Teams sends an entity for every
		// mention, so three mentions of the bot are three entities.
		out = strings.Replace(out, e.Text, "", 1)
		stripped = true
	}
	if !stripped {
		return a.Text
	}
	return strings.TrimSpace(out)
}
