// Package install puts the helper where Terraform looks for it and tells
// Terraform to use it.
package install

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

// Name is fixed by Terraform: terraform-credentials-<the name in the config>.
const Name = "terraform-credentials-registry"

var (
	// Quoted text, which can hold "/*" ("registry.terraform.io/*/*") or "//",
	// or else a comment.
	quotedOrComment = regexp.MustCompile(`"(?:\\.|[^"\\\n])*"|#[^\n]*|//[^\n]*|(?s:/\*.*?\*/)`)
	// A block at the start of a line.
	helperBlock = regexp.MustCompile(`(?m)^[ \t]*credentials_helper[ \t]+"?([^"\s{]+)`)
	// What we can put in a quoted string without escaping it.
	profileName = regexp.MustCompile(`^[A-Za-z0-9_.@/+=:-][A-Za-z0-9_.@/+=: -]*$`)
)

// Options say where to install from and to.
type Options struct {
	Executable string // the running helper
	Home       string // the user's home directory
	ConfigFile string // Terraform's CLI configuration
	Profile    string // the AWS profile to log in with; empty: whatever is active
}

// Run copies the helper to Terraform's plugin directory and adds it to the CLI
// configuration. It changes nothing when the configuration can't be completed.
func Run(o Options, out io.Writer) error {
	if o.Profile != "" && !profileName.MatchString(o.Profile) {
		return fmt.Errorf("unsupported characters in profile name %q", o.Profile)
	}
	config, err := os.ReadFile(o.ConfigFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	configured := false
	if found := helperBlock.FindSubmatch(withoutComments(config)); found != nil {
		if name := string(found[1]); name != "registry" {
			return fmt.Errorf("%s already uses the credentials helper %q, and Terraform allows only one", o.ConfigFile, name)
		}
		configured = true
	}

	// Terraform ignores a helper that is only on the PATH, without a warning.
	target := filepath.Join(o.Home, ".terraform.d", "plugins", Name)
	if err := copyExecutable(o.Executable, target); err != nil {
		return fmt.Errorf("installing the helper: %w", err)
	}
	_, _ = fmt.Fprintf(out, "Installed %s\n", target)

	if configured {
		_, _ = fmt.Fprintf(out, "%s already uses this helper; left as it is\n", o.ConfigFile)
		return nil
	}
	if err := appendTo(o.ConfigFile, config, block(o.Profile)); err != nil {
		return fmt.Errorf("configuring Terraform: %w", err)
	}
	_, _ = fmt.Fprintf(out, "Added the helper to %s\n", o.ConfigFile)
	return nil
}

func withoutComments(config []byte) []byte {
	return quotedOrComment.ReplaceAllFunc(config, func(match []byte) []byte {
		if match[0] == '"' {
			return match
		}
		return nil
	})
}

func block(profile string) string {
	args := ""
	if profile != "" {
		args = fmt.Sprintf("  args = [\"--profile\", \"%s\"]\n", profile)
	}
	return "credentials_helper \"registry\" {\n" + args + "}\n"
}

func appendTo(path string, existing []byte, text string) (err error) {
	if len(existing) > 0 {
		text = "\n" + text
		if existing[len(existing)-1] != '\n' {
			text = "\n" + text
		}
	}
	// Private when we create it, because people keep tokens in this file.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	_, err = f.WriteString(text)
	return err
}

// copyExecutable replaces target in one step, so a Terraform that runs at the
// same time never finds half a file.
func copyExecutable(source, target string) (err error) {
	from, err := os.Stat(source)
	if err != nil {
		return err
	}
	if to, err := os.Stat(target); err == nil && os.SameFile(from, to) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	tmp, err := os.CreateTemp(filepath.Dir(target), "."+Name+"-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		return errors.Join(err, tmp.Close())
	}
	if err := errors.Join(tmp.Chmod(0o755), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}
