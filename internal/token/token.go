// Package token makes the registry's login token: a presigned
// sts:GetCallerIdentity request, bound to one registry host. The registry sends
// the request to STS and learns which AWS identity signed it.
//
// The format is a contract with the registry's authorizer. Change it there first.
package token

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

const (
	prefix      = "aws4."
	boundHeader = "X-Terraform-Registry"
	lifetime    = 15 * time.Minute // the longest the registry accepts

	// Region is where the request is signed for. The registry runs there, and
	// session tokens from any region are valid in it.
	Region = "eu-west-1"

	// SHA-256 of an empty body.
	emptyBody = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// Hosts are the registry's stages, the only hosts a token is ever made for.
// Terraform asks its helper about every registry it talks to, and a token for
// another host would hand that host a proof of the caller's AWS identity.
var Hosts = []string{
	"registry.connectstudios.com",
	"registry.test.connectstudios.com",
	"test.registry.connectstudios.com", // the test stage's first name; remove it once that stage has moved
}

// IsRegistry reports whether host is one of ours.
func IsRegistry(host string) bool {
	return slices.Contains(Hosts, strings.ToLower(host))
}

// Mint signs a token for host. It makes no network call.
func Mint(ctx context.Context, creds aws.Credentials, host string, now time.Time) (string, error) {
	if !IsRegistry(host) {
		return "", fmt.Errorf("%q is not a Connect Studios registry", host)
	}
	query := url.Values{
		"Action":        {"GetCallerIdentity"},
		"Version":       {"2011-06-15"},
		"X-Amz-Expires": {strconv.Itoa(int(lifetime.Seconds()))},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://sts."+Region+".amazonaws.com/?"+query.Encode(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set(boundHeader, strings.ToLower(host))
	signed, _, err := v4.NewSigner().PresignHTTP(ctx, creds, req, emptyBody, "sts", Region, now)
	if err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString([]byte(signed)), nil
}
