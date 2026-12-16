package entra

import "crypto/x509"

// Endpoints are the addresses of one Microsoft cloud: where tokens come
// from (Login), where Graph answers (Graph), the scope asked with the
// client's credentials (Scope = Graph + "/.default") and the base of the
// tokens' issuer (Issuer).
type Endpoints struct {
	Login, Graph, Scope, Issuer string
}

// IssuerOf is the issuer of the ID tokens of tenant on this cloud:
// Issuer + "/" + tenant + "/v2.0". Pure.
func (e Endpoints) IssuerOf(tenant string) string {
	return e.Issuer + "/" + tenant + "/v2.0"
}

// clouds is the closed list of clouds (owner's decision, 2026-12-15: the
// addresses are never typed). The national clouds are not tried, and the
// issuer of the China cloud is not checked: a wrong one only keeps the
// automatic link closed.
var clouds = map[string]Endpoints{
	"global":   endpoints("https://login.microsoftonline.com", "https://graph.microsoft.com", "https://login.microsoftonline.com"),
	"usgov":    endpoints("https://login.microsoftonline.us", "https://graph.microsoft.us", "https://login.microsoftonline.us"),
	"usgovdod": endpoints("https://login.microsoftonline.us", "https://dod-graph.microsoft.us", "https://login.microsoftonline.us"),
	"china":    endpoints("https://login.chinacloudapi.cn", "https://microsoftgraph.chinacloudapi.cn", "https://login.partner.microsoftonline.cn"),
}

func endpoints(login, graph, issuer string) Endpoints {
	return Endpoints{Login: login, Graph: graph, Scope: graph + "/.default", Issuer: issuer}
}

// testCloud is set only by cloud_entratest.go (build tag entratest, never
// in a published build): the "test" cloud of the trial without a tenant,
// with the only CA its client trusts.
var testCloud func() (Endpoints, *x509.CertPool, bool)

// CloudEndpoints is the closed list of clouds; false for any other name,
// an address included. Pure.
func CloudEndpoints(cloud string) (Endpoints, bool) {
	if e, ok := clouds[cloud]; ok {
		return e, true
	}
	if cloud == "test" && testCloud != nil {
		e, _, ok := testCloud()
		return e, ok
	}
	return Endpoints{}, false
}

// resolveCloud is the addon's default resolver: the cloud's addresses and,
// for the test cloud only, the CA its client trusts (nil: the system's).
func resolveCloud(cloud string) (Endpoints, *x509.CertPool, bool) {
	if e, ok := clouds[cloud]; ok {
		return e, nil, true
	}
	if cloud == "test" && testCloud != nil {
		return testCloud()
	}
	return Endpoints{}, nil, false
}
