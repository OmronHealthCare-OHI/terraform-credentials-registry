package install

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func options(t *testing.T) Options {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "download")
	write(t, exe, "binary v1")
	return Options{Executable: exe, Home: filepath.Join(dir, "home"), ConfigFile: filepath.Join(dir, "terraformrc")}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func target(o Options) string {
	return filepath.Join(o.Home, ".terraform.d", "plugins", "terraform-credentials-registry")
}

func TestFreshInstall(t *testing.T) {
	o := options(t)
	if err := Run(o, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, target(o)); got != "binary v1" {
		t.Errorf("installed %q", got)
	}
	if info, err := os.Stat(target(o)); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("mode = %v, err = %v", info.Mode(), err)
	}
	if got, want := read(t, o.ConfigFile), "credentials_helper \"registry\" {\n}\n"; got != want {
		t.Errorf("config = %q, want %q", got, want)
	}
	if info, err := os.Stat(o.ConfigFile); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("config mode = %v, err = %v", info.Mode(), err)
	}
	left, err := os.ReadDir(filepath.Dir(target(o)))
	if err != nil || len(left) != 1 {
		t.Errorf("temporary files left behind: %v, err = %v", left, err)
	}
}

func TestSecondInstallUpgradesAndKeepsTheConfig(t *testing.T) {
	o := options(t)
	for _, version := range []string{"binary v1", "binary v2"} {
		write(t, o.Executable, version)
		if err := Run(o, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(t, target(o)); got != "binary v2" {
		t.Errorf("installed %q", got)
	}
	if n := strings.Count(read(t, o.ConfigFile), "credentials_helper"); n != 1 {
		t.Errorf("%d helper blocks, want 1", n)
	}
}

func TestSavedArgsAreWhatInstallWrote(t *testing.T) {
	for profile, want := range map[string]string{"": "", "omron dev/a@b": "--profile|omron dev/a@b"} {
		o := options(t)
		o.Profile = profile
		write(t, o.ConfigFile, "plugin_cache_dir = \"/cache\"\n")
		if err := Run(o, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		args, err := SavedArgs(o.ConfigFile)
		if err != nil || strings.Join(args, "|") != want {
			t.Errorf("profile %q: args = %q, want %q (err = %v)", profile, args, want, err)
		}
	}
}

func TestInstallFromTheInstalledCopy(t *testing.T) {
	o := options(t)
	if err := Run(o, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	o.Executable = target(o)
	if err := Run(o, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, target(o)); got != "binary v1" {
		t.Errorf("installed %q", got)
	}
}

func TestExistingConfigIsKept(t *testing.T) {
	for name, existing := range map[string]string{
		"with a last newline":     "plugin_cache_dir = \"/cache\"\n",
		"without a last newline":  "plugin_cache_dir = \"/cache\"",
		"another helper after #":  "# credentials_helper \"other\" {}\n",
		"another helper after //": "// credentials_helper \"other\" {}\n",
		"another helper in /* */": "/*\ncredentials_helper \"other\" {}\n*/\n",
		"this helper in /* */":    "/*\ncredentials_helper \"registry\" {}\n*/\n",
	} {
		t.Run(name, func(t *testing.T) {
			o := options(t)
			o.Profile = "omron-dev"
			write(t, o.ConfigFile, existing)
			if err := Run(o, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			want := strings.TrimSuffix(existing, "\n") + "\n\ncredentials_helper \"registry\" {\n  args = [\"--profile\", \"omron-dev\"]\n}\n"
			if got := read(t, o.ConfigFile); got != want {
				t.Errorf("config = %q, want %q", got, want)
			}
		})
	}
}

func TestRefusalsChangeNothing(t *testing.T) {
	for name, tc := range map[string]struct{ config, profile string }{
		"another helper":                     {"credentials_helper \"vault\" {\n}\n", ""},
		"another helper, no quotes":          {"  credentials_helper vault {}\n", ""},
		"another helper after a comment":     {"/* mine */ credentials_helper \"vault\" {}\n", ""},
		"another helper between comments":    {"/* a */\ncredentials_helper \"vault\" {}\n/* b */\n", ""},
		"another helper after a quoted /*":   {"x = \"host/*/*\"\ncredentials_helper \"vault\" {}\ny = \"host/*/*\"\n", ""},
		"another helper after a quoted \\\"": {"x = \"a\\\"/*\"\ncredentials_helper \"vault\" {}\n# */\n", ""},
		"another helper around a comment":    {"credentials_helper/* mine */vault {}\n", ""},
		"another helper on two lines":        {"credentials_helper\n\"vault\" {}\n", ""},
		"another helper, quoted keyword":     {"\"credentials_helper\" \"vault\" {}\n", ""},
		"another helper after a setting":     {"disable_checkpoint = true credentials_helper \"vault\" {}\n", ""},
		"a helper without a name":            {"credentials_helper {}\n", ""},
		"a config Terraform can't read":      {"plugin_cache_dir = \n{{\n", ""},
		"quote in the profile":               {"", `a"]}`},
		"template in the profile":            {"", "${x}"},
		"newline in the profile":             {"", "a\nb"},
	} {
		t.Run(name, func(t *testing.T) {
			o := options(t)
			o.Profile = tc.profile
			write(t, o.ConfigFile, tc.config)
			if err := Run(o, &bytes.Buffer{}); err == nil {
				t.Fatal("accepted")
			}
			if got := read(t, o.ConfigFile); got != tc.config {
				t.Errorf("config changed to %q", got)
			}
			if _, err := os.Stat(target(o)); !os.IsNotExist(err) {
				t.Errorf("the helper was installed anyway (%v)", err)
			}
		})
	}
}
