package teamsbot

import (
	"slices"
	"strings"
)

// Tenants is which Microsoft 365 organisations the bot serves. The zero value
// serves nobody, and NewHandler refuses it.
type Tenants struct {
	ids []string
	any bool
}

// AllowTenants serves exactly these tenant ids. Blank ids are left out.
func AllowTenants(ids ...string) Tenants {
	var t Tenants
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			t.ids = append(t.ids, id)
		}
	}
	return t
}

// AnyTenant serves every organisation. The token check does not say which
// organisation a message comes from, so with AnyTenant anyone who can install
// the bot can use it.
func AnyTenant() Tenants {
	return Tenants{any: true}
}

func (t Tenants) empty() bool { return !t.any && len(t.ids) == 0 }

// allows compares without case, because a GUID is the same value in either.
func (t Tenants) allows(id string) bool {
	return t.any || slices.ContainsFunc(t.ids, func(allowed string) bool { return strings.EqualFold(allowed, id) })
}

// Rejection is why the handler acknowledged an activity and did nothing with it.
type Rejection string

const (
	// RejectedChannel is an activity from a channel that is not Teams.
	RejectedChannel Rejection = "channel_not_msteams"
	// RejectedTenantMissing is an activity that names no tenant. Teams always
	// names one, so it is refused even with AnyTenant.
	RejectedTenantMissing Rejection = "tenant_missing"
	// RejectedTenantNotAllowed is an activity from an organisation that is not in
	// HandlerConfig.Tenants.
	RejectedTenantNotAllowed Rejection = "tenant_not_allowed"
	// RejectedDuplicate is an activity that HandlerConfig.Claims has seen before.
	// It is the connector doing its job and not a refusal.
	RejectedDuplicate Rejection = "duplicate"
)

// rejection is why act is not served, or "" when it is.
func (t Tenants) rejection(act *Activity) Rejection {
	tenant := act.ChannelData.Tenant.ID
	switch {
	case act.ChannelID != ChannelIDTeams:
		return RejectedChannel
	case tenant == "":
		return RejectedTenantMissing
	case !t.allows(tenant):
		return RejectedTenantNotAllowed
	}
	return ""
}
