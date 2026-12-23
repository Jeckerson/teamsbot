package teamsbot

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// AppType is how the bot's app registration is scoped in Microsoft Entra ID. It
// is the "Bot Type" shown on the bot's configuration page in Azure.
type AppType string

const (
	// SingleTenant is a bot registered for one organisation, which is what
	// Azure creates today.
	SingleTenant AppType = "SingleTenant"
	// MultiTenant is a bot registered for any organisation. Azure no longer
	// creates these, and existing ones keep working.
	MultiTenant AppType = "MultiTenant"
)

// App identifies the bot to Microsoft. It holds no secret, so it is safe to
// print.
type App struct {
	// ID is the application (client) ID of the bot's app registration.
	ID string
	// Type is SingleTenant or MultiTenant. There is no default: a wrong guess
	// would show up later as every message being refused.
	Type AppType
	// TenantID is the directory (tenant) ID of the registration. Required for
	// SingleTenant, and not used for MultiTenant.
	TenantID string
}

// check reports what is missing or unknown in app.
func (app App) check() error {
	if strings.TrimSpace(app.ID) == "" {
		return errors.New("teamsbot: App.ID is empty")
	}
	switch app.Type {
	case MultiTenant:
		return nil
	case SingleTenant:
		if strings.TrimSpace(app.TenantID) == "" {
			return errors.New("teamsbot: App.TenantID is empty, and a SingleTenant bot needs it")
		}
		return nil
	default:
		return fmt.Errorf("teamsbot: App.Type is %q, want %q or %q", app.Type, SingleTenant, MultiTenant)
	}
}

// issuers are the token issuers an inbound token may name.
//
// A single-tenant bot accepts more than its own tenant's issuer. The connector
// has issued single-tenant tokens under both the login.microsoftonline.com and
// the sts.windows.net authorities, with and without a version suffix, and the
// Teams channel itself uses the shared Bot Framework issuer even for a
// single-tenant bot. Accepting the shared issuer opens nothing: the audience,
// the signature and the serviceurl claim still tie every token to this bot.
func (app App) issuers() []string {
	if app.Type != SingleTenant {
		return []string{botFrameworkIssuer}
	}
	tenant := strings.TrimSpace(app.TenantID)
	return []string{
		botFrameworkIssuer,
		"https://login.microsoftonline.com/" + tenant + "/",
		"https://login.microsoftonline.com/" + tenant + "/v2.0",
		"https://sts.windows.net/" + tenant + "/",
		"https://sts.windows.net/" + tenant + "/v2.0",
	}
}

// tokenURL is where the bot's own token is requested: its tenant's authority
// for a single-tenant bot, the shared Bot Framework one otherwise.
func (app App) tokenURL() string {
	authority := "botframework.com"
	if app.Type == SingleTenant {
		authority = strings.TrimSpace(app.TenantID)
	}
	return "https://login.microsoftonline.com/" + url.PathEscape(authority) + "/oauth2/v2.0/token"
}
