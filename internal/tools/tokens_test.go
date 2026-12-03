package tools

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"
)

func TestTokensAre256RandomBits(t *testing.T) {
	tk := NewTokens(nil)
	a, _, err := tk.Issue(Grant{Node: "n1"})
	if err != nil {
		t.Fatal(err)
	}
	b, _, _ := tk.Issue(Grant{Node: "n1"})
	raw, err := base64.RawURLEncoding.DecodeString(a)
	if err != nil || len(raw) != 32 || a == b {
		t.Fatalf("tokens %q and %q: want two different 32-byte base64url strings", a, b)
	}
	for _, k := range []string{"", "x", a[:42], a + "A", a[:42] + "*"} {
		if _, ok := tk.Lookup(k); ok {
			t.Errorf("Lookup(%q) accepted", k)
		}
	}
	var none *Tokens
	if _, ok := none.Lookup(a); ok {
		t.Error("a nil set accepted a token")
	}
}

// A token opens only its grant, for many requests, until it is revoked or
// two minutes have passed.
func TestTokenLifetime(t *testing.T) {
	clock := time.Unix(1_700_000_000, 0)
	tk := NewTokens(func() time.Time { return clock })
	g := Grant{Node: "n1", Version: "k1|10", Size: 10}
	token, revoke, _ := tk.Issue(g)
	other, revokeOther, _ := tk.Issue(Grant{Node: "n2", Version: "k2|20", Size: 20})
	for range 50 {
		if got, ok := tk.Lookup(token); !ok || got != g {
			t.Fatalf("Lookup() = %+v, %v; want %+v", got, ok, g)
		}
	}
	if got, _ := tk.Lookup(other); got.Node != "n2" {
		t.Fatalf("the second token opens %q", got.Node)
	}
	revokeOther()
	revokeOther()
	if _, ok := tk.Lookup(other); ok {
		t.Error("a revoked token still opens its file")
	}
	clock = clock.Add(TokenTTL - time.Second)
	if _, ok := tk.Lookup(token); !ok {
		t.Error("refused before two minutes")
	}
	clock = clock.Add(time.Second)
	if _, ok := tk.Lookup(token); ok {
		t.Error("accepted after two minutes")
	}
	revoke()
	if tk.Len() != 0 {
		t.Errorf("%d tokens left", tk.Len())
	}
}

func TestTokensAreBounded(t *testing.T) {
	clock := time.Unix(1_700_000_000, 0)
	tk := NewTokens(func() time.Time { return clock })
	for i := range maxTokens {
		if _, _, err := tk.Issue(Grant{Node: "n"}); err != nil {
			t.Fatalf("Issue() #%d: %v", i, err)
		}
	}
	if _, _, err := tk.Issue(Grant{Node: "n"}); !errors.Is(err, ErrTooManyTokens) {
		t.Fatalf("Issue() over the bound = %v", err)
	}
	clock = clock.Add(TokenTTL)
	if _, _, err := tk.Issue(Grant{Node: "n"}); err != nil || tk.Len() != 1 {
		t.Fatalf("expired tokens were not swept: %v, %d left", err, tk.Len())
	}
}

func TestRedact(t *testing.T) {
	in := `http://orrby-internal:8090/internal/tools/blob/AbC-_9: Invalid data; "/internal/tools/blob/xyz?x" and /internal/tools/blob/`
	want := `http://orrby-internal:8090/internal/tools/blob/[redacted]: Invalid data; "/internal/tools/blob/[redacted]?x" and /internal/tools/blob/[redacted]`
	if got := Redact(in); got != want {
		t.Errorf("Redact() =\n%s\nwant\n%s", got, want)
	}
}
