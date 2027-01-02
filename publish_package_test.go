package main

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const validPackage = `{"name": "luscii/demo", "require": {"php": "^8.4"}}`

// packageRepository is a checkout with a PHP package in php/, next to other code,
// and what GitHub tells a job that runs on its tag php-1.2.0.
func packageRepository(t *testing.T, composerJSON string) (dir string, env map[string]string) {
	t.Helper()
	dir, env = moduleRepository(t)
	if err := os.MkdirAll(filepath.Join(dir, "php", "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"composer.json": composerJSON, "src/Demo.php": "<?php\n"} {
		if err := os.WriteFile(filepath.Join(dir, "php", name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git(t, dir, "add", "php")
	git(t, dir, "commit", "--quiet", "--message", "package")
	maps.Copy(env, map[string]string{
		"GITHUB_REPOSITORY": "Luscii/demo", "GITHUB_REPOSITORY_OWNER": "Luscii",
		"GITHUB_REF_NAME": "php-1.2.0", "GITHUB_SHA": git(t, dir, "rev-parse", "HEAD"),
		"PACKAGE": "luscii/demo", "DIRECTORY": "php",
	})
	return dir, env
}

// withFakeComposer is for the tests that aren't about what Composer says.
func withFakeComposer(t *testing.T, env map[string]string) {
	t.Helper()
	fake := t.TempDir()
	if err := os.WriteFile(filepath.Join(fake, "composer"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	env["PATH"] = fake + ":" + os.Getenv("PATH")
}

func TestPackDescribesThePackage(t *testing.T) {
	for name, tc := range map[string]struct {
		env                 map[string]string
		tag, version, stage string
	}{
		"on its own tag":              {nil, "php-1.2.0", "1.2.0", "prd"},
		"in a repository of its own":  {map[string]string{"GITHUB_REF_NAME": "1.2.0"}, "1.2.0", "1.2.0", "prd"},
		"from a branch, with version": {map[string]string{"GITHUB_REF_TYPE": "branch", "GITHUB_REF_NAME": "main", "VERSION": "1.0.7", "STAGE": "test"}, "main", "1.0.7", "dev"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, env := packageRepository(t, validPackage)
			withFakeComposer(t, env)
			maps.Copy(env, tc.env)
			outputs := pack(t, dir, env)

			archive, err := os.ReadFile(filepath.Join(outputs["directory"], "module.tar.gz"))
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]any{
				"vendor": "luscii", "name": "demo", "version": tc.version,
				"source_url": "https://github.com/Luscii/demo", "tag": tc.tag, "commit_sha": env["GITHUB_SHA"],
				"archive_sha256": fmt.Sprintf("%x", sha256.Sum256(archive)),
				"description":    `Names "and" tags`, "keywords": []any{"labels", "naming"},
			}
			if got := manifestOf(t, outputs); !reflect.DeepEqual(got, want) {
				t.Errorf("manifest is %v, want %v", got, want)
			}
			_, files := unpacked(t, outputs)
			if got := strings.Join(slices.Sorted(maps.Keys(files)), " "); got != "composer.json src/Demo.php" {
				t.Errorf("packed the files %s", got)
			}
			prefix := "omron-eu-" + tc.stage + "-terraform-registry-"
			delete(outputs, "directory")
			if want := map[string]string{
				"role":     "arn:aws:iam::988492303533:role/services/shared-terraform-registry/" + prefix + "publisher-luscii-demo",
				"bucket":   prefix + "incoming",
				"function": "arn:aws:lambda:eu-west-1:988492303533:function:" + prefix + "publish:live",
			}; !maps.Equal(outputs, want) {
				t.Errorf("goes to %v, want %v", outputs, want)
			}
		})
	}
}

func refusePackage(t *testing.T, dir string, env map[string]string, want string) {
	t.Helper()
	env["RUNNER_TEMP"] = t.TempDir()
	env["GITHUB_OUTPUT"] = filepath.Join(t.TempDir(), "output")
	out, err := script(t, dir, "pack.sh", env)
	if err == nil || !strings.Contains(out, "::error::") || !strings.Contains(out, want) {
		t.Errorf("got %v and %q, want an error with %q", err, out, want)
	}
	if _, err := os.Stat(env["GITHUB_OUTPUT"]); err == nil {
		t.Error("it still says where to publish")
	}
}

func TestPackRefusesAPackage(t *testing.T) {
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"of the other organization":       {map[string]string{"PACKAGE": "omron/demo"}, "package is luscii/<name>"},
		"without a vendor":                {map[string]string{"PACKAGE": "demo"}, "package is luscii/<name>"},
		"with a path as its name":         {map[string]string{"PACKAGE": "luscii/demo/../other"}, "package is luscii/<name>"},
		"that is a module too":            {map[string]string{"MODULE": "demo/null"}, "set module or package, not both"},
		"on another language's tag":       {map[string]string{"GITHUB_REF_NAME": "dotnet-1.2.0"}, "like php-1.2.0, not dotnet-1.2.0"},
		"on a tag that moves":             {map[string]string{"GITHUB_REF_NAME": "php-1"}, "like php-1.2.0, not php-1"},
		"on a branch":                     {map[string]string{"GITHUB_REF_TYPE": "branch"}, "doesn't run on a tag"},
		"without a composer.json":         {map[string]string{"DIRECTORY": ""}, "no composer.json in the root of the repository; set directory"},
		"in a folder with something else": {map[string]string{"DIRECTORY": "demo"}, "no composer.json in demo"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, env := packageRepository(t, validPackage)
			withFakeComposer(t, env)
			maps.Copy(env, tc.env)
			refusePackage(t, dir, env, tc.want)
		})
	}
}

func needComposer(t *testing.T) {
	t.Helper()
	if err := exec.Command("composer", "--version").Run(); err != nil {
		if os.Getenv("REQUIRE_COMPOSER") != "" {
			t.Fatalf("REQUIRE_COMPOSER is set, but composer doesn't run: %v", err)
		}
		t.Skipf("composer doesn't run: %v", err)
	}
}

// With the real Composer: one wrong version constraint in the registry would
// block the package's other versions too.
func TestPackHasComposerCheckThePackage(t *testing.T) {
	needComposer(t)
	for name, tc := range map[string]struct {
		committed string
		want      string // empty when it is fine
	}{
		"valid":                         {validPackage, ""},
		"a wrong constraint":            {`{"name": "luscii/demo", "require": {"psr/log": "^^3"}}`, "composer.json isn't valid"},
		"a wrong constraint for itself": {`{"name": "luscii/demo", "require-dev": {"psr/log": "one..2"}}`, "composer.json isn't valid"},
		"a PHP version in words":        {`{"name": "luscii/demo", "require": {"php": "not a version"}}`, "composer.json isn't valid"},
		"only a warning":                {`{"name": "luscii/demo", "require": {"ext-json": "*", "psr/log": "*"}}`, ""},
		"no JSON":                       {`{`, "composer.json isn't valid"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, env := packageRepository(t, tc.committed)
			// What counts is the commit, not this, and not another file that the job uses.
			left := map[bool]string{true: "{", false: validPackage}[tc.want == ""]
			for _, file := range []string{"php/composer.json", "other.json"} {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(left), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			env["COMPOSER"] = filepath.Join(dir, "other.json")
			if tc.want == "" {
				pack(t, dir, env)
				return
			}
			refusePackage(t, dir, env, tc.want)
		})
	}
}

func TestPackRunsNothingFromThePackage(t *testing.T) {
	needComposer(t)
	ran := filepath.Join(t.TempDir(), "ran")
	dir, env := packageRepository(t, `{"name": "luscii/demo", "scripts": {
		"init": "touch `+ran+`", "command": "touch `+ran+`", "pre-command-run": "touch `+ran+`"}}`)
	pack(t, dir, env)
	if _, err := os.Stat(ran); err == nil {
		t.Error("Composer ran a script of the package")
	}
}

// The checks before it, for a tag like php-1.2.0. All cases are in TestCheckRelease.
func TestCheckReleaseOfAPackage(t *testing.T) {
	for name, tc := range map[string]struct{ release, commit, want string }{
		"still the release": {`{"draft": false, "prerelease": false}`, "abc", ""},
		"withdrawn":         {"", "abc", "php-1.2.0 has no release any more"},
		"a pre-release now": {`{"draft": false, "prerelease": true}`, "abc", "php-1.2.0 is no longer a full release"},
		"on another commit": {`{"draft": false, "prerelease": false}`, "def", "php-1.2.0 is on another commit now"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := t.TempDir()
			gh := strings.NewReplacer("OmronHealthCare-OHI/terraform-null-label", "Luscii/demo", "tags/1.2.0", "tags/php-1.2.0").Replace(fakeGH)
			if err := os.WriteFile(filepath.Join(fake, "gh"), []byte(gh), 0o700); err != nil {
				t.Fatal(err)
			}
			out, err := script(t, fake, "check-release.sh", map[string]string{
				"PATH": fake + ":" + os.Getenv("PATH"), "GITHUB_REPOSITORY": "Luscii/demo",
				"GITHUB_SHA": "abc", "TAG": "php-1.2.0",
				"FAKE_RELEASE": tc.release, "FAKE_COMMIT": `{"sha": "` + tc.commit + `"}`,
			})
			if (err == nil) != (tc.want == "") || !strings.Contains(out, tc.want) {
				t.Errorf("got %v and %q, want %q", err, out, tc.want)
			}
		})
	}
}

func TestPublishAPackage(t *testing.T) {
	for name, tc := range map[string]struct {
		answer, want string
		ok           bool
	}{
		"published":     {`{"status": "published"}`, "::notice::Published luscii/demo 1.2.0.\n", true},
		"already there": {`{"status": "unchanged"}`, "::notice::luscii/demo 1.2.0 was already published, exactly like this.\n", true},
		"refused":       {`{"status": "rejected", "reason": "no"}`, "::error::The registry refused luscii/demo 1.2.0: no\n", false},
	} {
		t.Run(name, func(t *testing.T) { publishPackage(t, tc.answer, tc.want, tc.ok) })
	}
}

func publishPackage(t *testing.T, answer, message string, ok bool) {
	t.Helper()
	dir, env := packageRepository(t, validPackage)
	withFakeComposer(t, env)
	outputs := pack(t, dir, env)
	packed, hash := outputs["directory"], manifestOf(t, outputs)["archive_sha256"].(string)
	fake := t.TempDir()
	if err := os.WriteFile(filepath.Join(fake, "aws"), []byte(fakeAWS), 0o700); err != nil {
		t.Fatal(err)
	}
	out, err := script(t, dir, "publish.sh", map[string]string{
		"PATH": fake + ":" + os.Getenv("PATH"),
		"FAKE": fake, "FAKE_ANSWER": answer, "FAKE_ERROR": "None", "FAKE_BREAKS": "",
		"PACKED": packed, "BUCKET": "incoming", "FUNCTION": "publish:live",
	})
	if (err == nil) != ok || out != message {
		t.Errorf("got %v and %q, want success %t and %q", err, out, ok, message)
	}
	calls, err := os.ReadFile(filepath.Join(fake, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	const upload = "s3api put-object --bucket incoming --key composer/packages/luscii/demo/1.2.0"
	want := upload + ".tar.gz --body " + packed + "/module.tar.gz\n" +
		upload + ".json --body " + packed + "/manifest.json\n" +
		"lambda invoke --function-name publish:live --cli-binary-format raw-in-base64-out " +
		`--payload {"vendor":"luscii","name":"demo","version":"1.2.0","archive_sha256":"` + hash + `"} ` +
		"--query FunctionError --output text " + packed + "/answer.json\n"
	if string(calls) != want {
		t.Errorf("called\n%swant\n%s", calls, want)
	}
}
