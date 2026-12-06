package admission

import (
	"net/http/httptest"
	"testing"
)

func TestTenantsIdentify(t *testing.T) {
	ts, err := ParseTenants("k1=acme, k2=acme,k3=globex")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		header, tenant string
		ok             bool
	}{
		{"Bearer k1", "acme", true},
		{"Bearer k2", "acme", true},
		{"Bearer k3", "globex", true},
		{"Bearer nope", "", false},
		{"k1", "", false}, // missing "Bearer "
		{"", "", false},
	}
	for _, c := range cases {
		r := httptest.NewRequest("POST", "/", nil)
		if c.header != "" {
			r.Header.Set("Authorization", c.header)
		}
		tenant, ok := ts.Identify(r)
		if tenant != c.tenant || ok != c.ok {
			t.Errorf("%q: got (%q, %v), want (%q, %v)", c.header, tenant, ok, c.tenant, c.ok)
		}
	}
}

func TestTenantsNoKeysAcceptsAll(t *testing.T) {
	ts, err := ParseTenants("")
	if err != nil {
		t.Fatal(err)
	}
	tenant, ok := ts.Identify(httptest.NewRequest("POST", "/", nil))
	if !ok || tenant != DefaultTenant || ts.Enabled() {
		t.Fatalf("got (%q, %v, enabled=%v)", tenant, ok, ts.Enabled())
	}
}

func TestParseTenantsRejectsBadInput(t *testing.T) {
	for _, s := range []string{"k1", "=acme", "k1=", "k1=a,k1=b"} {
		if _, err := ParseTenants(s); err == nil {
			t.Errorf("ParseTenants(%q) accepted bad input", s)
		}
	}
}
