package admission

import (
	"fmt"
	"net/http"
	"strings"
)

// DefaultTenant is the tenant for every request when no API keys are set.
const DefaultTenant = "default"

// Tenants maps API keys to tenant names. Several keys may belong to one
// tenant, and they then share its rate limit.
//
// This is deliberately simple (keys given on the command line, compared as
// plain strings): enough to separate tenants for rate limiting, not a
// production authentication system.
type Tenants struct {
	keys map[string]string // API key -> tenant
}

// ParseTenants parses "key=tenant,key=tenant". An empty string gives no
// keys: every request is accepted as DefaultTenant.
func ParseTenants(s string) (*Tenants, error) {
	t := &Tenants{keys: make(map[string]string)}
	for part := range strings.SplitSeq(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, tenant, ok := strings.Cut(part, "=")
		if !ok || key == "" || tenant == "" {
			return nil, fmt.Errorf("api key %q: want key=tenant", part)
		}
		if _, dup := t.keys[key]; dup {
			return nil, fmt.Errorf("api key listed twice")
		}
		t.keys[key] = tenant
	}
	return t, nil
}

// Identify returns the tenant for r's "Authorization: Bearer <key>" header.
// ok is false if keys are set and r has no known key.
func (t *Tenants) Identify(r *http.Request) (tenant string, ok bool) {
	if len(t.keys) == 0 {
		return DefaultTenant, true
	}
	key, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found {
		return "", false
	}
	tenant, ok = t.keys[strings.TrimSpace(key)]
	return tenant, ok
}

// Enabled reports whether API keys are required.
func (t *Tenants) Enabled() bool { return len(t.keys) > 0 }
