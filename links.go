package teamsbot

import "net/url"

// TabLink is a link that opens one of your app's personal tabs inside Teams. A
// plain link to the tab's page would open it in the browser instead.
//
// teamsAppID is the id Teams knows the app by. For an app uploaded to an
// organisation's catalog it can differ from the id in the manifest. entityID is
// the entityId of one of the manifest's staticTabs. The link is empty when
// either is.
func TabLink(teamsAppID, entityID string) string {
	if teamsAppID == "" || entityID == "" {
		return ""
	}
	return "https://teams.microsoft.com/l/entity/" + url.PathEscape(teamsAppID) + "/" + url.PathEscape(entityID)
}

// MessageLink is a link that opens a post at the top level of a channel, where
// messageID is what Client.Post returned. The link is empty when ref is not a
// Teams channel or there is no id: a link to a chat has another shape.
func MessageLink(ref ConversationRef, messageID string) string {
	if ref.ChannelID != ChannelIDTeams || ref.ConversationType != ConversationTypeChannel || messageID == "" {
		return ""
	}
	q := url.Values{"parentMessageId": {messageID}}
	if ref.TenantID != "" {
		q.Set("tenantId", ref.TenantID)
	}
	return "https://teams.microsoft.com/l/message/" + url.PathEscape(channelRoot(ref.ConversationID)) + "/" +
		url.PathEscape(messageID) + "?" + q.Encode()
}
