package teamsbot

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// ErrAddressRefused means a serviceUrl is not the Bot Connector, so nothing was
// sent to it. It is a refusal and not a failed delivery: trying again gives the
// same answer.
var ErrAddressRefused = errors.New("teamsbot: refused to send to this address")

// connectorHosts are the only hosts the bot's token is sent to, and so the only
// hosts an activity may name as its serviceUrl. They are the service addresses
// Microsoft lists in "Send proactive messages":
// https://learn.microsoft.com/en-us/microsoftteams/platform/bots/how-to/conversations/send-proactive-messages
//
// The regional addresses an activity carries (/emea/, /amer/ and others) differ
// only in the path, which is why this is a list of hosts.
//
// Microsoft's GCC High and DoD hosts are left out on purpose. Those clouds have
// their own login and token issuer, which this package does not know, so a bot
// there would fail in a less obvious place.
//
// A host Microsoft adds later is refused until it is listed here. That costs a
// missed message and leaves a log line, while accepting unknown hosts would give
// the bot's token to anyone who names one.
var connectorHosts = []string{
	"smba.trafficmanager.net",            // public cloud
	"smba.infra.gcc.teams.microsoft.com", // GCC
}

// checkConnectorURL returns an error wrapping ErrAddressRefused unless raw is an
// https URL on a Bot Connector host, on the default port.
//
// The URL is parsed and not compared by prefix, because
// https://smba.trafficmanager.net@evil.example/ and
// https://smba.trafficmanager.net.evil.example/ both start with the right
// characters and reach somebody else.
func checkConnectorURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: the URL does not parse", ErrAddressRefused)
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case u.Scheme != "https":
		return fmt.Errorf("%w: scheme %q on host %q, want https", ErrAddressRefused, u.Scheme, host)
	case u.User != nil || u.Port() != "":
		return fmt.Errorf("%w: host %q with userinfo or a port", ErrAddressRefused, host)
	case !slices.Contains(connectorHosts, host):
		return fmt.Errorf("%w: host %q is not a Bot Connector host", ErrAddressRefused, host)
	}
	return nil
}

// hostOf is the host named in raw, for a log line or an error. Empty when raw
// does not parse.
func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
