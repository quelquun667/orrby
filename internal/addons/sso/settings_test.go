package sso

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestSSOParseSettings(t *testing.T) {
	s, err := ParseSettings(nil)
	if err != nil || s.Configured() || !slices.Equal(s.Scopes, DefaultScopes) || s.GroupsClaim != "groups" ||
		s.UsernameClaim != "preferred_username" {
		t.Fatalf("defaults: %+v, %v", s, err)
	}
	s, err = ParseSettings([]byte(`{"issuer":" https://idp.example/realms/orrby ","clientId":"orrby","scopes":["email"],"accessGroup":"staff"}`))
	if err != nil || s.Issuer != "https://idp.example/realms/orrby" || !slices.Equal(s.Scopes, []string{"openid", "email"}) {
		t.Fatalf("%+v, %v", s, err)
	}
	bad := map[string]string{
		`{"issuer":"http://idp.example","clientId":"c"}`:                                                  keyIssuerHTTPS,
		`{"issuer":"HTTP://idp.example","clientId":"c"}`:                                                  keyIssuerHTTPS,
		`{"issuer":"idp.example","clientId":"c"}`:                                                         keyIssuerHTTPS,
		`{"issuer":"https://","clientId":"c"}`:                                                            keyIssuerInvalid,
		`{"issuer":"https://u:p@idp.example","clientId":"c"}`:                                             keyIssuerInvalid,
		`{"issuer":"https://idp.example?x=1","clientId":"c"}`:                                             keyIssuerInvalid,
		`{"issuer":"https://idp.example#f","clientId":"c"}`:                                               keyIssuerInvalid,
		`{"issuer":"https://idp.example"}`:                                                                keyRequired,
		`{"clientId":"c"}`:                                                                                keyRequired,
		`{"issuer":"https://idp.example","clientId":"c","x":1}`:                                           keyUnknown,
		`{"issuer":"https://idp.example","clientId":"a\u0000b"}`:                                          keyUnknown,
		`{"issuer":"https://idp.example","clientId":"c","scopes":["a b"]}`:                                keyScopeInvalid,
		`{"issuer":"https://idp.example","clientId":"c","scopes":["a\"b"]}`:                               keyScopeInvalid,
		`{"issuer":"https://idp.example","clientId":"c","groupsClaim":"a b"}`:                             keyClaimInvalid,
		`{"issuer":"https://idp.example","clientId":"c","caCert":"not a pem"}`:                            keyCAInvalid,
		`{"issuer":"https://idp.example","clientId":"c","buttonLabel":"` + strings.Repeat("é", 65) + `"}`: keyLabelInvalid,
		`[]`: keyUnknown,
	}
	for raw, key := range bad {
		if _, err := ParseSettings([]byte(raw)); !hasKey(err, key) {
			t.Errorf("%s: %v, want %s", raw, err, key)
		}
	}
}

// The button's setting is the provider's name: at most 40 characters, and
// no character that changes the direction of the text around it.
func TestButtonLabelIsAShortNameWithoutInvisibleCharacters(t *testing.T) {
	parse := func(label string) (Settings, error) {
		raw, _ := json.Marshal(map[string]any{"issuer": "https://idp.example", "clientId": "c", "accessGroup": "g", "buttonLabel": label})
		return ParseSettings(raw)
	}
	if s, err := parse(strings.Repeat("é", 40)); err != nil || s.ButtonLabel != strings.Repeat("é", 40) {
		t.Fatalf("40 characters: %q, %v", s.ButtonLabel, err)
	}
	if _, err := parse(strings.Repeat("é", 41)); !hasKey(err, keyLabelInvalid) {
		t.Errorf("41 characters: %v, want %s", err, keyLabelInvalid)
	}
	if _, err := parse("Entra\x07 ID"); !hasKey(err, keyLabelInvalid) {
		t.Errorf("a control character: %v, want %s", err, keyLabelInvalid)
	}
	// Direction marks, embeddings and isolates, invisible and separator
	// characters are refused (owner's decision, 2026-11-26). They are built
	// from their code points: a source file never holds them.
	mark := func(r rune) string { return string(r) }
	for _, dirty := range []string{
		"Entra" + mark(0x202e) + " ID",
		mark(0x200f) + "Entra ID" + mark(0x200e),
		mark(0x2066) + "Entra" + mark(0x2069) + " ID",
		"Entra" + mark(0x061c) + " ID" + mark(0x202a),
		"Entra ID" + mark(0x200b),
		"Entra" + mark(0x0085) + "ID",
		"Entra ID" + mark(0x2028),
		"Entra ID" + mark(0x2029),
		mark(0xfeff) + "Entra ID",
	} {
		if s, err := parse(dirty); !hasKey(err, keyLabelInvalid) {
			t.Errorf("%q accepted as %q, %v", dirty, s.ButtonLabel, err)
		}
	}
	// The joiners some scripts need stay.
	if s, err := parse("Entra" + mark(0x200c) + "ID"); err != nil || s.ButtonLabel != "Entra"+mark(0x200c)+"ID" {
		t.Errorf("a non-joiner: %q, %v", s.ButtonLabel, err)
	}
}
