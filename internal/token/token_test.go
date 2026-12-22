package token

import (
	"context"
	"encoding/base64"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
)

var creds = aws.Credentials{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "not-a-real-secret", SessionToken: "session"}

func decode(t *testing.T, tok string) *url.URL {
	t.Helper()
	encoded, ok := strings.CutPrefix(tok, "aws4.")
	if !ok {
		t.Fatal("the token has no aws4. prefix")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("not base64url without padding: %v", err)
	}
	u, err := url.Parse(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// The registry refuses a token that breaks any of these.
func TestMintKeepsTheContract(t *testing.T) {
	now := time.Date(2026, 12, 22, 14, 0, 0, 0, time.UTC)
	tok, err := Mint(context.Background(), creds, "registry.connectstudios.com", now)
	if err != nil {
		t.Fatal(err)
	}
	u := decode(t, tok)
	if u.Scheme != "https" || u.Host != "sts.eu-west-1.amazonaws.com" || u.Path != "/" {
		t.Errorf("not the regional STS endpoint: %s://%s%s", u.Scheme, u.Host, u.Path)
	}
	q := u.Query()
	for name, want := range map[string]string{
		"Action":        "GetCallerIdentity",
		"Version":       "2011-06-15",
		"X-Amz-Expires": "900",
		"X-Amz-Date":    "20261222T140000Z",
	} {
		if got := q.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if !slices.Contains(strings.Split(q.Get("X-Amz-SignedHeaders"), ";"), "x-terraform-registry") {
		t.Errorf("not bound to the registry: signed headers are %q", q.Get("X-Amz-SignedHeaders"))
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(q.Get("X-Amz-Signature")) {
		t.Error("no signature")
	}
	allowed := []string{"Action", "Version", "X-Amz-Algorithm", "X-Amz-Credential", "X-Amz-Date", "X-Amz-Expires", "X-Amz-Security-Token", "X-Amz-SignedHeaders", "X-Amz-Signature"}
	for name, values := range q {
		if !slices.Contains(allowed, name) || len(values) != 1 {
			t.Errorf("unexpected or repeated parameter %s", name)
		}
	}
	if strings.Contains(u.String(), creds.SecretAccessKey) {
		t.Error("the token holds the secret key")
	}
}

// The header's value isn't in the URL, so only the signature shows the binding.
func TestMintBindsToTheHost(t *testing.T) {
	now := time.Now()
	signature := func(host string) string {
		tok, err := Mint(context.Background(), creds, host, now)
		if err != nil {
			t.Fatal(err)
		}
		return decode(t, tok).Query().Get("X-Amz-Signature")
	}
	if signature(Hosts[0]) == signature(Hosts[1]) {
		t.Error("tokens for two hosts have the same signature")
	}
	if signature(Hosts[0]) != signature(strings.ToUpper(Hosts[0])) {
		t.Error("the case of the host changes the signature")
	}
}

func TestOtherHosts(t *testing.T) {
	for _, host := range []string{
		"", "registry.terraform.io", "app.terraform.io", "connectstudios.com",
		"registry.connectstudios.com.evil.example", "evil-registry.connectstudios.com",
		"registry.connectstudios.com:8443", "registry.connectstudios.com/", " registry.connectstudios.com",
	} {
		if IsRegistry(host) {
			t.Errorf("%q counts as ours", host)
		}
		if tok, err := Mint(context.Background(), creds, host, time.Now()); err == nil || tok != "" {
			t.Errorf("minted a token for %q", host)
		}
	}
}
