package teamsbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// adaptiveCardType is the content type of an Adaptive Card.
const adaptiveCardType = "application/vnd.microsoft.card.adaptive"

// maxErrorBody bounds how much of a refusal is kept in a StatusError.
const maxErrorBody = 512

// Client sends activities to the Bot Connector. It is safe for concurrent use.
//
// It never tries again by itself, because only the caller knows whether sending
// a message twice is acceptable. A StatusError says what is needed to decide.
type Client struct {
	tokens TokenProvider
	http   *http.Client
}

// NewClient returns a client that sends with the given token. httpClient may be
// nil for a plain client with a timeout. Its redirect policy is not used: no
// redirect is followed.
func NewClient(tokens TokenProvider, httpClient *http.Client) *Client {
	return &Client{tokens: tokens, http: withoutRedirects(httpClient)}
}

// StatusError means Microsoft answered a request with a status that is not a
// success.
type StatusError struct {
	StatusCode int
	// RetryAfter is how long Microsoft asks to wait, usually with a 429. Zero
	// when it did not say.
	RetryAfter time.Duration
	// Body is the start of the answer, which usually names the reason, such as
	// "BotNotInConversationRoster".
	Body string
}

func (e *StatusError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("status %d", e.StatusCode)
	}
	return fmt.Sprintf("status %d: %s", e.StatusCode, e.Body)
}

func newStatusError(resp *http.Response) *StatusError {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	e := &StatusError{StatusCode: resp.StatusCode, Body: string(body)}
	if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && seconds > 0 {
		e.RetryAfter = time.Duration(seconds) * time.Second
	}
	return e
}

// Send sends msg to the conversation and returns the id of the new message,
// which Update takes. In a channel, a ref taken from a thread sends to that
// thread. The id can be empty when the connector does not name one; the message
// was sent all the same.
func (c *Client) Send(ctx context.Context, ref ConversationRef, msg Message) (id string, err error) {
	activity, err := messageActivity(msg)
	if err != nil {
		return "", err
	}
	return c.sendActivity(ctx, http.MethodPost, ref, "", activity)
}

// Post sends msg as a new post at the top level of a channel, even when ref was
// taken from a thread in it. MessageLink makes a link from the id it returns.
// Outside a channel it is the same as Send.
func (c *Client) Post(ctx context.Context, ref ConversationRef, msg Message) (id string, err error) {
	ref.ConversationID = channelRoot(ref.ConversationID)
	return c.Send(ctx, ref, msg)
}

// Update replaces a message the bot sent before. activityID is what Send
// returned or, to replace the card that was just tapped, the tap's
// ConversationRef.ReplyToID. A bot can replace only its own messages.
func (c *Client) Update(ctx context.Context, ref ConversationRef, activityID string, msg Message) error {
	if activityID == "" {
		return errors.New("teamsbot: Update needs the id of the message to replace")
	}
	activity, err := messageActivity(msg)
	if err != nil {
		return err
	}
	activity["id"] = activityID
	_, err = c.sendActivity(ctx, http.MethodPut, ref, activityID, activity)
	return err
}

// SendTyping shows the typing indicator. Teams hides it after a few seconds or
// when the next message arrives.
func (c *Client) SendTyping(ctx context.Context, ref ConversationRef) error {
	_, err := c.sendActivity(ctx, http.MethodPost, ref, "", map[string]any{"type": "typing"})
	return err
}

func messageActivity(msg Message) (map[string]any, error) {
	if msg.Text == "" && msg.Card == nil {
		return nil, errors.New("teamsbot: the message has neither text nor a card")
	}
	activity := map[string]any{"type": typeMessage}
	if msg.Text != "" {
		activity["text"] = msg.Text
	}
	if msg.Card != nil {
		activity["attachments"] = []any{map[string]any{"contentType": adaptiveCardType, "content": msg.Card}}
	}
	return activity, nil
}

// threadMarker is what Teams adds to a channel's conversation id to name one
// thread in it.
const threadMarker = ";messageid="

// channelRoot is a conversation id without the thread it may name.
func channelRoot(conversationID string) string {
	root, _, _ := strings.Cut(conversationID, threadMarker)
	return root
}

// sendActivity sends one activity: a new one, or a replacement for activityID
// when that is not empty. It returns the id in the connector's answer.
func (c *Client) sendActivity(ctx context.Context, method string, ref ConversationRef, activityID string, activity map[string]any) (string, error) {
	endpoint, err := conversationURL(ref, "activities")
	if err != nil {
		return "", err
	}
	if activityID != "" {
		endpoint += "/" + url.PathEscape(activityID)
	}
	body, err := json.Marshal(activity)
	if err != nil {
		return "", fmt.Errorf("teamsbot: encode the activity: %w", err)
	}
	// The ResourceResponse. An answer that cannot be read is still a message that
	// was sent, so it is not an error: the caller would send it twice.
	var answer struct {
		ID string `json:"id"`
	}
	err = c.do(ctx, method, endpoint, body, func(r io.Reader) error {
		_ = json.NewDecoder(r).Decode(&answer)
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("teamsbot: %s a %v activity: %w", method, activity["type"], err)
	}
	return answer.ID, nil
}

// conversationURL is {serviceUrl}/v3/conversations/{id}/{resource}, checked to
// be on a Bot Connector host before anything asks for a token.
//
// The conversation id is escaped as one path segment. It comes from an activity
// or from your own store, and unescaped it could name another resource.
func conversationURL(ref ConversationRef, resource string) (string, error) {
	if ref.ConversationID == "" {
		return "", fmt.Errorf("%w: the reference has no conversation id", ErrAddressRefused)
	}
	if err := checkConnectorURL(ref.ServiceURL); err != nil {
		return "", err
	}
	return strings.TrimRight(ref.ServiceURL, "/") + "/v3/conversations/" + url.PathEscape(ref.ConversationID) + "/" + resource, nil
}

// maxAnswer bounds an answer that is decoded.
const maxAnswer = 8 << 20

// do makes one request with the bot's token and hands the answer to read. The
// caller has checked endpoint.
func (c *Client) do(ctx context.Context, method, endpoint string, body []byte, read func(io.Reader) error) error {
	token, err := c.tokens.Token(ctx)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return errors.New("the request could not be built")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return withoutURL(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return newStatusError(resp)
	}
	return read(io.LimitReader(resp.Body, maxAnswer))
}

// withoutURL removes the URL that net/http puts in its errors. It names a
// conversation, or carries the permission to read a file, and an error usually
// ends up in a log.
func withoutURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
