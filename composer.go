package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/OmronHealthCare-OHI/terraform-credentials-registry/internal/token"
)

// composerAuth is where Composer looks for logins. It wins over auth.json.
const composerAuth = "COMPOSER_AUTH"

// runComposer becomes the command in args, with a login for the registry in its
// environment. It only returns if that failed. Because the command takes the
// place of this process, its exit code, signals and terminal are its own.
func runComposer(ctx context.Context, creds aws.Credentials, profile string, args []string) error {
	path, err := exec.LookPath(args[0])
	if err != nil {
		return err
	}
	// Making a token doesn't ask AWS anything. With an expired login, Composer
	// would ask for a username, which nobody has.
	if err := checkLogin(ctx, creds, profile); err != nil {
		return fmt.Errorf("AWS doesn't accept your login, or can't be reached; sign in to AWS again or choose another --profile: %w", err)
	}
	// A token only works on its own host, and Composer only sends it there. So
	// nobody has to choose a stage.
	tokens := map[string]string{}
	for _, host := range token.Hosts {
		if tokens[host], err = token.Mint(ctx, creds, host, time.Now()); err != nil {
			return err
		}
	}
	auth, err := addLogins(os.Getenv(composerAuth), tokens)
	if err != nil {
		return err
	}
	if err := os.Setenv(composerAuth, auth); err != nil {
		return err
	}
	return fmt.Errorf("can't start %s: %w", args[0], syscall.Exec(path, args, os.Environ()))
}

// addLogins adds the tokens to the logins that are already in COMPOSER_AUTH. Its
// errors don't say what is in there.
func addLogins(existing string, tokens map[string]string) (string, error) {
	auth, bearer := map[string]json.RawMessage{}, map[string]json.RawMessage{}
	if existing != "" {
		if json.Unmarshal([]byte(existing), &auth) != nil || auth == nil {
			return "", errors.New(composerAuth + " is already set, but isn't a JSON object; correct it or unset it")
		}
	}
	if logins, ok := auth["bearer"]; ok {
		if json.Unmarshal(logins, &bearer) != nil || bearer == nil {
			return "", errors.New(`"bearer" in ` + composerAuth + " isn't a JSON object; correct it or unset " + composerAuth)
		}
	}
	for host, tok := range tokens {
		value, err := json.Marshal(tok)
		if err != nil {
			return "", err
		}
		bearer[host] = value
	}
	logins, err := json.Marshal(bearer)
	if err != nil {
		return "", err
	}
	auth["bearer"] = logins
	all, err := json.Marshal(auth)
	return string(all), err
}

// checkLogin asks AWS whose credentials these are. It needs the profile for its
// other settings, and because the SDK otherwise reads the one in AWS_PROFILE.
func checkLogin(ctx context.Context, creds aws.Credentials, profile string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(token.Region), config.WithSharedConfigProfile(profile),
		config.WithCredentialsProvider(aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) { return creds, nil })))
	if err != nil {
		return err
	}
	_, err = sts.NewFromConfig(cfg).GetCallerIdentity(ctx, nil)
	return err
}
