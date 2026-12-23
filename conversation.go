package teamsbot

// ChannelIDTeams is the channelId Teams puts on every activity.
const ChannelIDTeams = "msteams"

// The conversation types Teams sends, spelled as they are on the wire.
const (
	ConversationTypePersonal  = "personal"  // one person and the bot
	ConversationTypeGroupChat = "groupChat" // a chat of several people
	ConversationTypeChannel   = "channel"   // a channel of a team
)

// ConversationRef says where a message goes. Take it from an activity with
// [Activity.Ref]. To send a proactive message later, store it (it has stable
// JSON names) and give it back to [Client].
//
// ServiceURL must come from an activity that passed validation, never from
// configuration: it is the address the bot's token is sent to.
type ConversationRef struct {
	ChannelID      string `json:"channelId"`
	ServiceURL     string `json:"serviceUrl"`
	ConversationID string `json:"conversationId"`
	// ConversationType is one of the ConversationType constants, or empty when
	// Teams did not say. Empty does not mean private: see IsPrivateChat.
	ConversationType string `json:"conversationType,omitempty"`
	TenantID         string `json:"tenantId,omitempty"`

	// ActivityID is the activity this reference was taken from.
	ActivityID string `json:"activityId,omitempty"`
	// ReplyToID is the message the activity answers. For a tap on a card it is
	// the message that holds the card, which is what Client.Update replaces.
	// Empty for a typed message.
	ReplyToID string `json:"replyToId,omitempty"`

	// UserID is the person's Bot Framework id ("29:..."). It is specific to
	// this bot: another bot sees another id for the same person.
	UserID   string `json:"userId,omitempty"`
	UserName string `json:"userName,omitempty"`
	// UserAADID is the person's Microsoft Entra object id, the same in every
	// application. Teams leaves it out for bots and system activities.
	UserAADID string `json:"userAadObjectId,omitempty"`
}

// IsPrivateChat reports whether this conversation is one person and the bot.
//
// An unknown or missing type is not private. Use it to decide whether something
// about one person may be said here: telling a room cannot be undone, while
// holding back costs one sentence that says where to ask.
func (r ConversationRef) IsPrivateChat() bool {
	return r.ConversationType == ConversationTypePersonal
}

// Message is what the bot sends: text, an Adaptive Card, or both.
type Message struct {
	Text string
	// Card is an Adaptive Card as anything that encodes to its JSON: a
	// map[string]any, a struct of your own or a json.RawMessage. nil sends no
	// card.
	Card any
}

// Member is one participant of a conversation, as Teams reports them.
type Member struct {
	// UserID is the same value as ConversationRef.UserID.
	UserID string
	Name   string
	// AADObjectID is empty for a bot.
	AADObjectID string
	// Email and UserPrincipalName may be empty.
	Email             string
	UserPrincipalName string
}
