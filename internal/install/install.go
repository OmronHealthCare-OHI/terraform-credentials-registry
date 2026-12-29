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

	"github.com/hashicorp/hcl"
	"github.com/hashicorp/hcl/hcl/ast"
)

// Name is fixed by Terraform: terraform-credentials-<the name in the config>.
const Name = "terraform-credentials-registry"

// What we can put in a quoted string without escaping it.
var profileName = regexp.MustCompile(`^[A-Za-z0-9_.@/+=:-][A-Za-z0-9_.@/+=: -]*$`)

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
	helpers, err := activeHelpers(config)
	if err != nil {
		return fmt.Errorf("%s: %w", o.ConfigFile, err)
	}
	for _, name := range helpers {
		if name != "registry" {
			return fmt.Errorf("%s already uses the credentials helper %q, and Terraform allows only one", o.ConfigFile, name)
		}
	}

	// Terraform ignores a helper that is only on the PATH, without a warning.
	target := filepath.Join(o.Home, ".terraform.d", "plugins", Name)
	if err := copyExecutable(o.Executable, target); err != nil {
		return fmt.Errorf("installing the helper: %w", err)
	}
	_, _ = fmt.Fprintf(out, "Installed %s\n", target)

	if len(helpers) > 0 {
		_, _ = fmt.Fprintf(out, "%s already uses this helper; left as it is\n", o.ConfigFile)
		return nil
	}
	if err := appendTo(o.ConfigFile, config, block(o.Profile)); err != nil {
		return fmt.Errorf("configuring Terraform: %w", err)
	}
	_, _ = fmt.Fprintf(out, "Added the helper to %s\n", o.ConfigFile)
	return nil
}

// SavedArgs returns the args that configFile gives this helper. There are none
// when the helper isn't installed.
func SavedArgs(configFile string) ([]string, error) {
	text, err := os.ReadFile(configFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// The same shape as in Terraform's own code.
	var config struct {
		Helpers map[string]struct {
			Args []string `hcl:"args"`
		} `hcl:"credentials_helper"`
	}
	if err := hcl.Unmarshal(text, &config); err != nil {
		return nil, fmt.Errorf("%s: %w", configFile, err)
	}
	return config.Helpers["registry"].Args, nil
}

// activeHelpers returns the names of the helpers Terraform sees in its CLI
// configuration. It uses the parser Terraform itself uses for this file.
func activeHelpers(config []byte) ([]string, error) {
	file, err := hcl.ParseBytes(config)
	if err != nil {
		return nil, err
	}
	root, ok := file.Node.(*ast.ObjectList)
	if !ok {
		return nil, errors.New("not a Terraform CLI configuration")
	}
	var names []string
	for _, item := range root.Filter("credentials_helper").Items {
		if len(item.Keys) == 0 {
			return nil, errors.New("a credentials_helper block has no name")
		}
		name, ok := item.Keys[0].Token.Value().(string)
		if !ok {
			return nil, errors.New("a credentials_helper block has no name")
		}
		names = append(names, name)
	}
	return names, nil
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
