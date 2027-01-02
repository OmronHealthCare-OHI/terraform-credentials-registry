// terraform-credentials-registry logs Terraform and Composer in to the Connect
// Studios registry with the caller's AWS identity.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"

	"github.com/OmronHealthCare-OHI/terraform-credentials-registry/internal/install"
	"github.com/OmronHealthCare-OHI/terraform-credentials-registry/internal/token"
)

// Set by the release build.
var version = "dev"

const usage = `Logs Terraform and Composer in to the Connect Studios registry with your AWS identity.

Usage: terraform-credentials-registry [--profile <name>] <command>

Commands:
  install        set up Terraform to use this helper
  get <host>     answer Terraform's request for a login (Terraform runs this)
  token <host>   print a token that is valid for 15 minutes
  headers <host> print the login as JSON, for an AI assistant's MCP client
  composer -- <command>
                 run a command that uses Composer, with a login of 15 minutes
  version        print the version

Options:
`

// credentialsFunc finds the caller's AWS credentials.
type credentialsFunc func(ctx context.Context, profile string) (aws.Credentials, error)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, os.Stderr, awsCredentials); err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "terraform-credentials-registry:", err)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, credentials credentialsFunc) error {
	flags := flag.NewFlagSet(install.Name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprint(stderr, usage)
		flags.PrintDefaults()
	}
	profile := flags.String("profile", "", "AWS profile to log in with (default: the active credentials)")
	if err := flags.Parse(args); err != nil {
		// flag has already printed what is wrong.
		return flag.ErrHelp
	}

	command, rest := flags.Arg(0), flags.Args()
	if len(rest) > 0 {
		rest = rest[1:]
	}
	wants := map[string]int{"get": 1, "token": 1, "headers": 1, "install": 0, "version": 0}
	if n, known := wants[command]; known && len(rest) != n {
		return fmt.Errorf("%s takes %d argument(s) and got %d; options go before the command", command, n, len(rest))
	}

	switch command {
	case "get":
		// Terraform asks about every registry it uses. {} means "no login here".
		if !token.IsRegistry(rest[0]) {
			_, err := fmt.Fprintln(stdout, "{}")
			return err
		}
		tok, err := mint(ctx, credentials, *profile, rest[0])
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(map[string]string{"token": tok})
	case "token":
		if !token.IsRegistry(rest[0]) {
			return fmt.Errorf("%q is not a Connect Studios registry", rest[0])
		}
		tok, err := mint(ctx, credentials, *profile, rest[0])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, tok)
		return err
	case "headers":
		if !token.IsRegistry(rest[0]) {
			return fmt.Errorf("%q is not a Connect Studios registry", rest[0])
		}
		// Terraform passes the options that install saved. Here nobody does, so
		// that everyone can use the same MCP configuration.
		if *profile == "" {
			if err := parseSavedOptions(flags); err != nil {
				return err
			}
		}
		tok, err := mint(ctx, credentials, *profile, rest[0])
		if err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(map[string]string{"Authorization": "Bearer " + tok})
	case "composer":
		if len(rest) < 2 || rest[0] != "--" {
			return errors.New("composer takes a command after --, like: composer -- composer install; options go before composer")
		}
		// As for headers: log in with the profile that install saved.
		if *profile == "" {
			if err := parseSavedOptions(flags); err != nil {
				return err
			}
		}
		creds, err := credentials(ctx, *profile)
		if err != nil {
			return fmt.Errorf("no AWS credentials to log in with; sign in to AWS or choose a --profile: %w", err)
		}
		return runComposer(ctx, creds, *profile, rest[1:])
	case "install":
		return runInstall(*profile, stdout)
	case "version":
		_, err := fmt.Fprintln(stdout, version)
		return err
	case "store", "forget":
		return errors.New("terraform login and logout don't apply here: the login comes from your AWS credentials")
	case "":
		flags.Usage()
		return flag.ErrHelp
	default:
		return fmt.Errorf("unknown command %q", command)
	}
}

func mint(ctx context.Context, credentials credentialsFunc, profile, host string) (string, error) {
	creds, err := credentials(ctx, profile)
	if err != nil {
		return "", fmt.Errorf("no AWS credentials to log in to %s with; sign in to AWS or choose a --profile: %w", host, err)
	}
	return token.Mint(ctx, creds, host, time.Now())
}

func awsCredentials(ctx context.Context, profile string) (aws.Credentials, error) {
	options := []func(*config.LoadOptions) error{config.WithRegion(token.Region)}
	if profile != "" {
		options = append(options, config.WithSharedConfigProfile(profile))
	}
	cfg, err := config.LoadDefaultConfig(ctx, options...)
	if err != nil {
		return aws.Credentials{}, err
	}
	return cfg.Credentials.Retrieve(ctx)
}

func runInstall(profile string, stdout io.Writer) error {
	if runtime.GOOS == "windows" {
		return errors.New("install doesn't support Windows; use WSL")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	file := terraformConfig(home)
	return install.Run(install.Options{Executable: executable, Home: home, ConfigFile: file, Profile: profile}, stdout)
}

// parseSavedOptions reads the options that Terraform would run this helper with.
func parseSavedOptions(flags *flag.FlagSet) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	file := terraformConfig(home)
	args, err := install.SavedArgs(file)
	if err != nil {
		return err
	}
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("%s has the wrong args for this helper: %w", file, err)
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("%s has the wrong args for this helper: %q is not an option", file, flags.Arg(0))
	}
	return nil
}

// terraformConfig is where Terraform keeps its CLI configuration.
func terraformConfig(home string) string {
	if file := os.Getenv("TF_CLI_CONFIG_FILE"); file != "" {
		return file
	}
	return filepath.Join(home, ".terraformrc")
}
