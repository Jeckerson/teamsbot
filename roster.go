package teamsbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
)

// ErrMoreMembers means a conversation has more members than Members was asked
// for. The members it returned with the error are real, and they are not all.
var ErrMoreMembers = errors.New("teamsbot: the conversation has more members than the limit")

const (
	// rosterPageSize is Microsoft's own default. It allows 50 to 500.
	rosterPageSize = 200
	// maxEmptyPages stops a list that goes on without giving anybody. Whether
	// there is another page is the connector's word, so something has to.
	maxEmptyPages = 5
)

// Members returns who is in the conversation, at most limit people, in the
// connector's order: the team in a channel, the group in a group chat, and one
// person in a personal chat.
//
// When there are more than limit, it returns the first limit members together
// with ErrMoreMembers, so that a partial list is never mistaken for a full one.
func (c *Client) Members(ctx context.Context, ref ConversationRef, limit int) ([]Member, error) {
	if limit <= 0 {
		return nil, errors.New("teamsbot: Members needs a limit above zero")
	}
	// The paged call. The older one without pages is incomplete for a large
	// conversation, and does not say so.
	endpoint, err := conversationURL(ref, "pagedmembers")
	if err != nil {
		return nil, err
	}

	var (
		out   []Member
		next  string
		empty int
	)
	for {
		page, err := c.membersPage(ctx, endpoint, next)
		if err != nil {
			return nil, fmt.Errorf("teamsbot: read the members: %w", err)
		}
		for _, m := range page.Members {
			if len(out) == limit {
				return out, ErrMoreMembers
			}
			out = append(out, Member{
				UserID: m.ID, Name: m.Name, AADObjectID: m.AADObjectID,
				Email: m.Email, UserPrincipalName: m.UserPrincipalName,
			})
		}
		if page.Next == "" {
			return out, nil
		}
		if len(out) == limit {
			return out, ErrMoreMembers
		}
		if len(page.Members) > 0 {
			empty = 0
		} else if empty++; empty == maxEmptyPages {
			return nil, fmt.Errorf("teamsbot: read the members: %d empty pages in a row", empty)
		}
		next = page.Next
	}
}

type membersPage struct {
	Next    string           `json:"continuationToken"`
	Members []ChannelAccount `json:"members"`
}

func (c *Client) membersPage(ctx context.Context, endpoint, next string) (membersPage, error) {
	q := url.Values{"pageSize": {strconv.Itoa(rosterPageSize)}}
	if next != "" {
		q.Set("continuationToken", next)
	}
	var page membersPage
	err := c.do(ctx, http.MethodGet, endpoint+"?"+q.Encode(), nil, func(r io.Reader) error {
		if err := json.NewDecoder(r).Decode(&page); err != nil {
			return fmt.Errorf("decode the answer: %w", err)
		}
		return nil
	})
	return page, err
}
