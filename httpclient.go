package teamsbot

import (
	"net/http"
	"time"
)

// defaultTimeout bounds one call to Microsoft when the caller gave no client.
const defaultTimeout = 15 * time.Second

// withoutRedirects returns a copy of client that hands a redirect back as the
// answer and does not follow it. A nil client becomes one with defaultTimeout.
//
// Every request that carries a secret goes through this. The URL was checked
// before the request, and a redirect is a second URL nobody checked. Go removes
// the Authorization header when a redirect leaves the domain, but it sends the
// body again on a 307, and the body of a token request is the client secret.
func withoutRedirects(client *http.Client) *http.Client {
	if client == nil {
		client = &http.Client{Timeout: defaultTimeout}
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &c
}
