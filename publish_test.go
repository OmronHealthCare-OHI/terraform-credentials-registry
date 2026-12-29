package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// moduleRepository is a checkout with a module, and what GitHub tells a job
// that runs on its tag 1.2.0.
func moduleRepository(t *testing.T) (dir string, env map[string]string) {
	t.Helper()
	dir = t.TempDir()
	write := func(name, content string) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("main.tf", "# committed\n")
	write("demo/demo.tf", "# demo\n")
	git(t, dir, "init", "--quiet")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "--quiet", "--message", "module")
	// Neither of these is in the commit.
	write("main.tf", "# changed since\n")
	write("secret.txt", "left behind by an earlier step\n")

	event := filepath.Join(t.TempDir(), "event.json")
	payload := `{"repository": {"description": "Names \"and\" tags", "topics": ["labels", "naming"]}}`
	if err := os.WriteFile(event, []byte(payload), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, map[string]string{
		"STAGE":                   "production",
		"GITHUB_REPOSITORY":       "OmronHealthCare-OHI/terraform-null-label",
		"GITHUB_REPOSITORY_OWNER": "OmronHealthCare-OHI",
		"GITHUB_SERVER_URL":       "https://github.com",
		"GITHUB_REF_TYPE":         "tag",
		"GITHUB_REF_NAME":         "1.2.0",
		"GITHUB_SHA":              git(t, dir, "rev-parse", "HEAD"),
		"GITHUB_EVENT_PATH":       event,
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	// No settings of whoever runs the tests, such as signing.
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// script runs one of the action's scripts. The error is only for a refusal.
func script(t *testing.T, dir, name string, env map[string]string) (string, error) {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("publish", name))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	for key, value := range env {
		cmd.Env = append(cmd.Env, key+"="+value)
	}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return string(out), err
}

// pack runs pack.sh and returns its step outputs, or fails.
func pack(t *testing.T, dir string, env map[string]string) map[string]string {
	t.Helper()
	env = maps.Clone(env)
	env["RUNNER_TEMP"] = t.TempDir()
	env["GITHUB_OUTPUT"] = filepath.Join(t.TempDir(), "output")
	if out, err := script(t, dir, "pack.sh", env); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	written, err := os.ReadFile(env["GITHUB_OUTPUT"])
	if err != nil {
		t.Fatal(err)
	}
	outputs := map[string]string{}
	for line := range strings.Lines(string(written)) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		outputs[key] = value
	}
	return outputs
}

func manifestOf(t *testing.T, outputs map[string]string) map[string]any {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(outputs["directory"], "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := json.Unmarshal(text, &manifest); err != nil {
		t.Fatal(err)
	}
	return manifest
}

// unpacked is the archive's tar, and its files by name.
func unpacked(t *testing.T, outputs map[string]string) (content []byte, files map[string]string) {
	t.Helper()
	packed, err := os.ReadFile(filepath.Join(outputs["directory"], "module.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	unzipped, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		t.Fatal(err)
	}
	if content, err = io.ReadAll(unzipped); err != nil {
		t.Fatal(err)
	}
	files = map[string]string{}
	for reader := tar.NewReader(bytes.NewReader(content)); ; {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return content, files
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Typeflag == tar.TypeReg {
			text, err := io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
			files[header.Name] = fmt.Sprintf("%o %s", header.Mode, text)
		}
	}
}

func TestPackDescribesTheModule(t *testing.T) {
	dir, env := moduleRepository(t)
	outputs := pack(t, dir, env)

	archive, err := os.ReadFile(filepath.Join(outputs["directory"], "module.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"namespace": "omron", "name": "label", "system": "null", "version": "1.2.0",
		"source_url":     "https://github.com/OmronHealthCare-OHI/terraform-null-label",
		"tag":            "1.2.0",
		"commit_sha":     env["GITHUB_SHA"],
		"archive_sha256": fmt.Sprintf("%x", sha256.Sum256(archive)),
		"description":    `Names "and" tags`,
		"keywords":       []any{"labels", "naming"},
	}
	if got := manifestOf(t, outputs); !reflect.DeepEqual(got, want) {
		t.Errorf("manifest is %v, want %v", got, want)
	}
}

func TestPackTakesOnlyWhatIsCommitted(t *testing.T) {
	dir, env := moduleRepository(t)
	want := map[string]string{"main.tf": "644 # committed\n", "demo/demo.tf": "644 # demo\n"}
	if _, files := unpacked(t, pack(t, dir, env)); !reflect.DeepEqual(files, want) {
		t.Errorf("packed %q, want %q", files, want)
	}
}

// The registry only accepts a version again when its content is the same.
func TestPackingACommitAgainGivesTheSameContent(t *testing.T) {
	for _, directory := range []string{"", "demo"} {
		t.Run("directory "+directory, func(t *testing.T) {
			dir, env := moduleRepository(t)
			write := func(path, content string) {
				if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// Git would fill in the commit's tags and its age, and leaves a file out,
			// also when only the directory is packed.
			const unfilled = "$Format:%D, %cr$\n"
			write(filepath.Join(dir, "demo", "refs.txt"), unfilled)
			write(filepath.Join(dir, "demo", "notes.txt"), "not for the module\n")
			write(filepath.Join(dir, ".gitattributes"), "refs.txt export-subst\nnotes.txt export-ignore\n")
			// Committed all the same, so it belongs to the module.
			write(filepath.Join(dir, "demo", ".gitignore"), "refs.txt\n")
			git(t, dir, "add", "--force", ".gitattributes", "demo")
			git(t, dir, "commit", "--quiet", "--message", "attributes")
			env["GITHUB_SHA"] = git(t, dir, "rev-parse", "HEAD")
			env["DIRECTORY"] = directory
			first, files := unpacked(t, pack(t, dir, env))
			names := strings.Join(slices.Sorted(maps.Keys(files)), " ")
			want := map[string]string{
				"":     ".gitattributes demo/.gitignore demo/demo.tf demo/refs.txt main.tf",
				"demo": ".gitignore demo.tf refs.txt",
			}[directory]
			if names != want {
				t.Errorf("packed %s, want %s", names, want)
			}
			for name, file := range files {
				if strings.HasSuffix(name, "refs.txt") && !strings.HasSuffix(file, " "+unfilled) {
					t.Errorf("%s was changed to %q", name, file)
				}
			}

			// Everything that isn't in the commit differs the second time.
			// Without a fixed time, a directory gets the current one, in seconds.
			time.Sleep(1100 * time.Millisecond)
			env["TZ"] = "Asia/Tokyo"
			git(t, dir, "tag", "1.2.0")
			git(t, dir, "config", "tar.umask", "0077")
			if err := os.MkdirAll(filepath.Join(dir, ".git", "info"), 0o755); err != nil {
				t.Fatal(err)
			}
			write(filepath.Join(dir, ".git", "info", "attributes"), "main.tf export-ignore\ndemo.tf export-ignore\n")
			home := t.TempDir()
			write(filepath.Join(home, "attributes"), "*.tf export-ignore\n")
			write(filepath.Join(home, "config"), "[core]\n\tattributesFile = "+filepath.Join(home, "attributes")+"\n\tautocrlf = true\n")
			env["GIT_CONFIG_GLOBAL"] = filepath.Join(home, "config")
			if second, files := unpacked(t, pack(t, dir, env)); !bytes.Equal(first, second) {
				t.Errorf("the content differs; packed %q", files)
			}
		})
	}
}

func TestPackSaysWhereItGoes(t *testing.T) {
	const roles = "arn:aws:iam::988492303533:role/services/shared-terraform-registry/"
	const functions = "arn:aws:lambda:eu-west-1:988492303533:function:"
	for name, tc := range map[string]struct {
		env                        map[string]string
		module, role, stage, files string
	}{
		"by the repository's name": {
			module: "omron/label/null 1.2.0", role: "publisher-omron", stage: "prd", files: "demo/demo.tf main.tf",
		},
		"a name with dashes": {
			env:    map[string]string{"GITHUB_REPOSITORY": "OmronHealthCare-OHI/terraform-aws-lambda-service"},
			module: "omron/lambda-service/aws 1.2.0", role: "publisher-omron", stage: "prd", files: "demo/demo.tf main.tf",
		},
		"for Luscii": {
			env: map[string]string{
				"GITHUB_REPOSITORY": "Luscii/terraform-aws-ecs-service", "GITHUB_REPOSITORY_OWNER": "Luscii",
			},
			module: "luscii/ecs-service/aws 1.2.0", role: "publisher-luscii", stage: "prd", files: "demo/demo.tf main.tf",
		},
		"everything set, from a branch": {
			env: map[string]string{
				"GITHUB_REPOSITORY": "OmronHealthCare-OHI/shared-terraform-registry",
				"GITHUB_REF_TYPE":   "branch", "GITHUB_REF_NAME": "main",
				"STAGE": "test", "MODULE": "demo/null", "VERSION": "0.1.7", "DIRECTORY": "demo",
			},
			module: "omron/demo/null 0.1.7", role: "publisher-omron", stage: "dev", files: "demo.tf",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir, env := moduleRepository(t)
			maps.Copy(env, tc.env)
			outputs := pack(t, dir, env)

			manifest := manifestOf(t, outputs)
			module := fmt.Sprintf("%s/%s/%s %s", manifest["namespace"], manifest["name"], manifest["system"], manifest["version"])
			if module != tc.module {
				t.Errorf("packed %s, want %s", module, tc.module)
			}
			_, files := unpacked(t, outputs)
			if got := strings.Join(slices.Sorted(maps.Keys(files)), " "); got != tc.files {
				t.Errorf("packed the files %s, want %s", got, tc.files)
			}
			prefix := "omron-eu-" + tc.stage + "-terraform-registry-"
			delete(outputs, "directory")
			want := map[string]string{
				"role": roles + prefix + tc.role, "bucket": prefix + "incoming", "function": functions + prefix + "publish:live",
			}
			if !maps.Equal(outputs, want) {
				t.Errorf("goes to %v, want %v", outputs, want)
			}
		})
	}
}

func TestPackRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"another stage":        {map[string]string{"STAGE": "prod"}, "stage is production or test, not prod"},
		"another organization": {map[string]string{"GITHUB_REPOSITORY_OWNER": "someone"}, "someone can't publish"},
		"a repository that isn't called after a module": {
			map[string]string{"GITHUB_REPOSITORY": "OmronHealthCare-OHI/shared-workload"}, "set module",
		},
		"a module without a system": {map[string]string{"MODULE": "label"}, "module is <name>/<system>, not label"},
		"a branch":                  {map[string]string{"GITHUB_REF_TYPE": "branch"}, "doesn't run on a tag"},
		"a commit that isn't here":  {map[string]string{"GITHUB_SHA": strings.Repeat("0", 40)}, "run actions/checkout first"},
		"a directory that isn't there": {
			map[string]string{"DIRECTORY": "modules/x"}, "no directory modules/x",
		},
		"a file as the directory": {map[string]string{"DIRECTORY": "main.tf"}, "no directory main.tf"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, env := moduleRepository(t)
			maps.Copy(env, tc.env)
			env["RUNNER_TEMP"] = t.TempDir()
			env["GITHUB_OUTPUT"] = filepath.Join(t.TempDir(), "output")
			out, err := script(t, dir, "pack.sh", env)
			if err == nil || !strings.HasPrefix(out, "::error::") || !strings.Contains(out, tc.want) {
				t.Errorf("got %v and %q, want an error with %q", err, out, tc.want)
			}
			if _, err := os.Stat(env["GITHUB_OUTPUT"]); err == nil {
				t.Error("it still says where to publish")
			}
		})
	}
}

// fakeGH stands in for the GitHub CLI. It gives the release and the commit of tag
// 1.2.0, or nothing when that is empty, as GitHub does for a tag that is gone.
const fakeGH = `#!/usr/bin/env bash
set -euo pipefail
case "$1 $2 $3" in
  "api repos/OmronHealthCare-OHI/terraform-null-label/releases/tags/1.2.0 --jq") answer=$FAKE_RELEASE ;;
  "api repos/OmronHealthCare-OHI/terraform-null-label/commits/refs/tags/1.2.0 --jq") answer=$FAKE_COMMIT ;;
  *) echo "unexpected: $*" >&2; exit 2 ;;
esac
[[ -n $answer ]] || { echo "gh: Not Found (HTTP 404)" >&2; exit 1; }
jq -r "$4" <<<"$answer"
`

func TestCheckRelease(t *testing.T) {
	const full, commit = `{"draft": false, "prerelease": false}`, `{"sha": "abc"}`
	for name, tc := range map[string]struct {
		release, commit string
		want            string // empty when the run may go on
	}{
		"still the release":      {full, commit, ""},
		"withdrawn":              {"", commit, "has no release any more"},
		"a draft again":          {`{"draft": true, "prerelease": false}`, commit, "no longer a full release"},
		"a pre-release now":      {`{"draft": false, "prerelease": true}`, commit, "no longer a full release"},
		"on another commit":      {full, `{"sha": "def"}`, "on another commit now, def"},
		"without a tag any more": {full, "", "didn't say which commit"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := t.TempDir()
			if err := os.WriteFile(filepath.Join(fake, "gh"), []byte(fakeGH), 0o700); err != nil {
				t.Fatal(err)
			}
			out, err := script(t, fake, "check-release.sh", map[string]string{
				"PATH":              fake + ":" + os.Getenv("PATH"),
				"GITHUB_REPOSITORY": "OmronHealthCare-OHI/terraform-null-label",
				"GITHUB_SHA":        "abc", "TAG": "1.2.0",
				"FAKE_RELEASE": tc.release, "FAKE_COMMIT": tc.commit,
			})
			if tc.want == "" {
				if err != nil || out != "" {
					t.Errorf("got %v and %q, want no complaint", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(out, "::error::") || !strings.Contains(out, tc.want) {
				t.Errorf("got %v and %q, want an error with %q", err, out, tc.want)
			}
		})
	}
}

// fakeAWS stands in for the AWS CLI. It writes down each call, keeps a copy of what
// is uploaded, and gives the publish service's answer.
const fakeAWS = `#!/usr/bin/env bash
set -euo pipefail
[[ -z ${AWS_PROFILE+set} ]] || { echo "AWS_PROFILE is set" >&2; exit 1; }
echo "$*" >>"$FAKE/calls"
if [[ "$1 $2" == "$FAKE_BREAKS" ]]; then echo "broken" >&2; exit 254; fi
case "$1 $2" in
  "s3api put-object") cp "$8" "$FAKE/${6##*/}"; echo '{"ETag": "x"}' ;;
  "lambda invoke")
    echo "$FAKE_ANSWER" >"${!#}"
    echo "$FAKE_ERROR"
    ;;
esac
`

func TestPublish(t *testing.T) {
	const uploads = "s3api put-object --bucket incoming --key terraform/modules/omron/label/null/1.2.0"
	for name, tc := range map[string]struct {
		answer, functionError, breaks string
		want                          string
		calls                         int
		ok                            bool
	}{
		"published": {
			answer: `{"status": "published"}`,
			want:   "::notice::Published omron/label/null 1.2.0.\n", calls: 3, ok: true,
		},
		"already there": {
			answer: `{"status": "unchanged"}`,
			want:   "::notice::omron/label/null 1.2.0 was already published, exactly like this.\n", calls: 3, ok: true,
		},
		"refused": {
			answer: `{"status": "rejected", "reason": "100% wrong:\n::warning::x"}`,
			want:   "::error::The registry refused omron/label/null 1.2.0: 100%25 wrong:%0A::warning::x\n", calls: 3,
		},
		"the service failed": {
			answer: `{"errorMessage": "x"}`, functionError: "Unhandled",
			want: "::error::The registry couldn't publish omron/label/null 1.2.0. Run this job again: that is safe, and completes what is missing.\n", calls: 3,
		},
		"an unknown answer": {
			answer: `{}`,
			want:   "::error::The registry gave an answer this action doesn't know. Is there a newer version of it?\n", calls: 3,
		},
		"the upload failed":  {breaks: "s3api put-object", want: "broken\n", calls: 1},
		"the service is out": {breaks: "lambda invoke", want: "broken\n", calls: 3},
	} {
		t.Run(name, func(t *testing.T) {
			dir, env := moduleRepository(t)
			outputs := pack(t, dir, env)
			packed, hash := outputs["directory"], manifestOf(t, outputs)["archive_sha256"].(string)
			fake := t.TempDir()
			if err := os.WriteFile(filepath.Join(fake, "aws"), []byte(fakeAWS), 0o700); err != nil {
				t.Fatal(err)
			}
			functionError := tc.functionError
			if functionError == "" {
				functionError = "None"
			}
			out, err := script(t, dir, "publish.sh", map[string]string{
				"PATH": fake + ":" + os.Getenv("PATH"), "AWS_PROFILE": "the-jobs-own",
				"FAKE": fake, "FAKE_ANSWER": tc.answer, "FAKE_ERROR": functionError, "FAKE_BREAKS": tc.breaks,
				"PACKED": packed, "BUCKET": "incoming", "FUNCTION": "publish:live",
			})
			if (err == nil) != tc.ok || out != tc.want {
				t.Errorf("got %v and %q, want success %t and %q", err, out, tc.ok, tc.want)
			}

			calls, err := os.ReadFile(filepath.Join(fake, "calls"))
			if err != nil {
				t.Fatal(err)
			}
			want := []string{
				uploads + ".tar.gz --body " + packed + "/module.tar.gz",
				uploads + ".json --body " + packed + "/manifest.json",
				`lambda invoke --function-name publish:live --cli-binary-format raw-in-base64-out ` +
					`--payload {"namespace":"omron","name":"label","system":"null","version":"1.2.0","archive_sha256":"` + hash + `"} ` +
					`--query FunctionError --output text ` + packed + "/answer.json",
			}[:tc.calls]
			if got := strings.Split(strings.TrimSpace(string(calls)), "\n"); !slices.Equal(got, want) {
				t.Errorf("called\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}
