package cognito

import (
	"encoding/base64"
	"errors"
	"net/url"
	"testing"
)

func TestAuthorizeURL(t *testing.T) {
	p := NewPKCE()
	u, _ := url.Parse(AuthorizeURL(&AppConfig{CognitoDomain: "x.auth.us-east-1.amazoncognito.com", BastionClientID: "b1"}, p))
	q := u.Query()
	if u.Host != "x.auth.us-east-1.amazoncognito.com" || q.Get("client_id") != "b1" || q.Get("redirect_uri") != "http://localhost:7661/callback" ||
		q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") != p.Challenge || q.Get("state") != p.State {
		t.Fatal(u)
	}
}

func TestParseCallback(t *testing.T) {
	if c, err := ParseCallback("http://localhost:7661/callback?code=abc-1&state=s1", "s1"); err != nil || c != "abc-1" {
		t.Fatal(c, err)
	}
	if c, err := ParseCallback("?code=abc&state=s1", "s1"); err != nil || c != "abc" {
		t.Fatal(c, err)
	}
	for _, in := range []string{
		"http://localhost:7661/callback?code=abc&state=other",
		"http://localhost:7661/callback?error=access_denied&state=s1",
		"http://localhost:7661/callback?state=s1",
		"http://localhost:7661/callback?code=a%20b&state=s1",
	} {
		if _, err := ParseCallback(in, "s1"); !errors.Is(err, ErrLogin) {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestCheckUser(t *testing.T) {
	tok := func(email string) *Tokens {
		return &Tokens{IDToken: "h." + base64.RawURLEncoding.EncodeToString([]byte(`{"email":"`+email+`"}`)) + ".s"}
	}
	if err := CheckUser(tok("AI@example.com"), "ai@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := CheckUser(tok("human@example.com"), "ai@example.com"); !errors.Is(err, ErrLogin) {
		t.Fatal(err)
	}
	if err := CheckUser(&Tokens{IDToken: "garbage"}, "ai@example.com"); err == nil {
		t.Fatal("壊れたトークンが通る")
	}
}
