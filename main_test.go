package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

// invoke runs the command line with stand-in AWS credentials and reports which
// profiles they were asked for.
func invoke(credentialsErr error, args ...string) (stdout string, profiles []string, err error) {
	var out bytes.Buffer
	err = run(context.Background(), args, &out, &bytes.Buffer{}, func(_ context.Context, profile string) (aws.Credentials, error) {
		profiles = append(profiles, profile)
		return aws.Credentials{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "x"}, credentialsErr
	})
	return out.String(), profiles, err
}

func TestGet(t *testing.T) {
	// How Terraform calls it: the configured arguments first.
	out, profiles, err := invoke(nil, "--profile", "omron-dev", "get", "registry.connectstudios.com")
	if err != nil {
		t.Fatal(err)
	}
	var answer map[string]string
	if err := json.Unmarshal([]byte(out), &answer); err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if len(answer) != 1 || !strings.HasPrefix(answer["token"], "aws4.") {
		t.Error("the answer isn't one token")
	}
	if len(profiles) != 1 || profiles[0] != "omron-dev" {
		t.Errorf("profiles = %q", profiles)
	}
}

// Other registries get no token, and we don't even look for credentials.
func TestGetForAnotherRegistry(t *testing.T) {
	out, profiles, err := invoke(errors.New("not reached"), "get", "registry.terraform.io")
	if err != nil || out != "{}\n" || len(profiles) != 0 {
		t.Errorf("out = %q, profiles = %q, err = %v", out, profiles, err)
	}
}

func TestToken(t *testing.T) {
	out, _, err := invoke(nil, "token", "registry.test.connectstudios.com")
	if err != nil || !strings.HasPrefix(out, "aws4.") || strings.Count(out, "\n") != 1 {
		t.Errorf("not one line with a token (err = %v)", err)
	}
}

// An MCP client runs it without options, so the profile comes from what install
// wrote.
func TestHeaders(t *testing.T) {
	for name, tc := range map[string]struct {
		config  string
		options []string
		want    string
	}{
		"the saved profile":     {config: "credentials_helper \"registry\" {\n  args = [\"--profile\", \"omron-dev\"]\n}\n", want: "omron-dev"},
		"an option wins":        {config: "credentials_helper \"registry\" {\n  args = [\"--profile\", \"omron-dev\"]\n}\n", options: []string{"--profile", "other"}, want: "other"},
		"no saved profile":      {config: "credentials_helper \"registry\" {\n}\n"},
		"another helper's args": {config: "credentials_helper \"other\" {\n  args = [\"--profile\", \"x\"]\n}\n"},
		"no configuration":      {},
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "terraformrc")
			t.Setenv("TF_CLI_CONFIG_FILE", file)
			if tc.config != "" {
				write(t, file, tc.config)
			}
			out, profiles, err := invoke(nil, append(tc.options, "headers", "registry.connectstudios.com")...)
			if err != nil {
				t.Fatal(err)
			}
			var answer map[string]string
			if err := json.Unmarshal([]byte(out), &answer); err != nil {
				t.Fatalf("not JSON: %v", err)
			}
			if len(answer) != 1 || !strings.HasPrefix(answer["Authorization"], "Bearer aws4.") {
				t.Error("the answer isn't one Authorization header")
			}
			if len(profiles) != 1 || profiles[0] != tc.want {
				t.Errorf("profiles = %q, want %q", profiles, tc.want)
			}
		})
	}
}

func TestHeadersWithABrokenConfiguration(t *testing.T) {
	for name, config := range map[string]string{
		"not HCL": "credentials_helper \"registry\" {",
		// Without the dashes, everything after it would be ignored.
		"not an option":  "credentials_helper \"registry\" {\n  args = [\"profile\", \"omron-dev\"]\n}\n",
		"unknown option": "credentials_helper \"registry\" {\n  args = [\"--region\", \"x\"]\n}\n",
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "terraformrc")
			t.Setenv("TF_CLI_CONFIG_FILE", file)
			write(t, file, config)
			out, profiles, err := invoke(nil, "headers", "registry.connectstudios.com")
			if err == nil || !strings.Contains(err.Error(), file) {
				t.Errorf("err = %v, want one that names %s", err, file)
			}
			if out != "" || len(profiles) != 0 {
				t.Errorf("printed %d bytes, profiles = %q", len(out), profiles)
			}
		})
	}
}

func TestFailures(t *testing.T) {
	noLogin := errors.New("session expired")
	for name, tc := range map[string]struct {
		credentials error
		args        []string
		want        string
	}{
		"no credentials":           {noLogin, []string{"get", "registry.connectstudios.com"}, "session expired"},
		"token for another host":   {nil, []string{"token", "registry.terraform.io"}, "not a Connect Studios registry"},
		"headers for another host": {nil, []string{"headers", "registry.terraform.io"}, "not a Connect Studios registry"},
		"no host":                  {nil, []string{"get"}, "takes 1 argument"},
		"option after command":     {nil, []string{"install", "--profile", "x"}, "options go before the command"},
		"terraform login":          {nil, []string{"store", "registry.connectstudios.com"}, "don't apply here"},
		"unknown command":          {nil, []string{"delete"}, "unknown command"},
		"no command":               {nil, nil, "help"},
		"unknown option":           {nil, []string{"--region", "x", "get", "y"}, "help"},
	} {
		t.Run(name, func(t *testing.T) {
			out, _, err := invoke(tc.credentials, tc.args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one with %q", err, tc.want)
			}
			if out != "" {
				t.Errorf("printed %q", out)
			}
		})
	}
}

// The point of --profile: the login stays the same whatever is active.
func TestProfileWinsOverActiveCredentials(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "credentials"), "[pinned]\naws_access_key_id = AKIDPINNED\naws_secret_access_key = x\n")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "none"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "AKIDACTIVE")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "x")
	for profile, want := range map[string]string{"": "AKIDACTIVE", "pinned": "AKIDPINNED"} {
		creds, err := awsCredentials(context.Background(), profile)
		if err != nil || creds.AccessKeyID != want {
			t.Errorf("profile %q: key = %q, want %q (err = %v)", profile, creds.AccessKeyID, want, err)
		}
	}
}
