package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/OmronHealthCare-OHI/terraform-credentials-registry/internal/token"
)

// helperFor builds the helper and gives it an empty home, AWS keys and a
// stand-in for AWS that answers with status.
func helperFor(t *testing.T, status int) (run func(env []string, args ...string) *exec.Cmd, home string) {
	t.Helper()
	dir := t.TempDir()
	helper, home := filepath.Join(dir, "helper"), filepath.Join(dir, "home")
	if out, err := exec.Command("go", "build", "-o", helper, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	if err := os.Mkdir(home, 0o755); err != nil {
		t.Fatal(err)
	}
	aws := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = fmt.Fprint(w, `<GetCallerIdentityResponse><GetCallerIdentityResult><Account>1</Account></GetCallerIdentityResult></GetCallerIdentityResponse>`)
		} else {
			_, _ = fmt.Fprint(w, `<ErrorResponse><Error><Code>ExpiredToken</Code><Message>expired</Message></Error></ErrorResponse>`)
		}
	}))
	t.Cleanup(aws.Close)
	return func(env []string, args ...string) *exec.Cmd {
		cmd := exec.Command(helper, args...)
		cmd.Dir = home
		cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "AWS_ENDPOINT_URL_STS=" + aws.URL, "AWS_EC2_METADATA_DISABLED=true",
			"AWS_ACCESS_KEY_ID=AKIDEXAMPLE", "AWS_SECRET_ACCESS_KEY=not-a-real-secret"}, env...)
		return cmd
	}, home
}

// output runs cmd. What it prints may never have a token in it.
func output(t *testing.T, cmd *exec.Cmd) (stdout, stderr string, code int) {
	t.Helper()
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	if strings.Contains(out.String()+errs.String(), "aws4.") {
		t.Error("printed a token")
	}
	return out.String(), errs.String(), cmd.ProcessState.ExitCode()
}

func TestComposerBecomesTheCommand(t *testing.T) {
	run, home := helperFor(t, http.StatusOK)
	// $$ is the process that the caller started. So signals, such as Ctrl+C, go
	// straight to the command.
	cmd := run(nil, "composer", "--", "sh", "-c", `echo "$$|$1|$(cat)"; echo problem >&2; exit 7`, "sh", "--an option")
	cmd.Stdin = strings.NewReader("input")
	out, errs, code := output(t, cmd)
	if want := fmt.Sprintf("%d|--an option|input\n", cmd.Process.Pid); out != want || errs != "problem\n" || code != 7 {
		t.Errorf("stdout = %q, want %q; stderr = %q; exit code = %d", out, want, errs, code)
	}
	if files, err := os.ReadDir(home); err != nil || len(files) != 0 {
		t.Errorf("left %v behind (err = %v)", files, err)
	}
}

func TestComposerAddsTheLogins(t *testing.T) {
	run, home := helperFor(t, http.StatusOK)
	for name, tc := range map[string]struct{ existing, want string }{
		"not set":      {``, `{"bearer":{}}`},
		"other logins": {`{"github-oauth":{"github.com":"<a&b>"},"bearer":{"repo.example.com":"theirs"}}`, `{"bearer":{"repo.example.com":"theirs"},"github-oauth":{"github.com":"<a&b>"}}`},
		"an old login": {`{"bearer":{"registry.connectstudios.com":"old"}}`, `{"bearer":{}}`},
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "auth")
			_, errs, code := output(t, run([]string{"COMPOSER_AUTH=" + tc.existing}, "composer", "--", "sh", "-c", `printf %s "$COMPOSER_AUTH" >"$0"`, file))
			text, err := os.ReadFile(file)
			if err != nil || code != 0 {
				t.Fatalf("exit code %d: %s (err = %v)", code, errs, err)
			}
			var auth map[string]map[string]string
			if err := json.Unmarshal(text, &auth); err != nil {
				t.Fatalf("not JSON: %v", err)
			}
			for _, host := range token.Hosts {
				request, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(auth["bearer"][host], "aws4."))
				if err != nil || !bytes.Contains(request, []byte("X-Amz-Signature=")) {
					t.Errorf("no login for %s (err = %v)", host, err)
				}
				delete(auth["bearer"], host)
			}
			var want map[string]map[string]string
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			if fmt.Sprint(auth) != fmt.Sprint(want) {
				t.Errorf("the other logins are %v, want %v", auth, want)
			}
		})
	}
	// The AWS profile that install saved for Terraform, unless another is chosen.
	write(t, filepath.Join(home, ".terraformrc"), "credentials_helper \"registry\" {\n  args = [\"--profile\", \"saved\"]\n}\n")
	for _, options := range [][]string{nil, {"--profile", "chosen"}} {
		want := append([]string{"saved"}, options...)
		if _, errs, code := output(t, run(nil, append(options, "composer", "--", "true")...)); code != 1 || !strings.Contains(errs, want[len(want)-1]) {
			t.Errorf("options %q: exit code = %d, stderr = %q", options, code, errs)
		}
	}
}

// An AWS_PROFILE that doesn't exist doesn't matter when another one is chosen.
func TestComposerOnlyUsesTheChosenProfile(t *testing.T) {
	run, home := helperFor(t, http.StatusOK)
	write(t, filepath.Join(home, "config"), "[profile chosen]\naws_access_key_id = AKIDEXAMPLE\naws_secret_access_key = not-a-real-secret\n")
	env := []string{"AWS_PROFILE=missing", "AWS_CONFIG_FILE=" + filepath.Join(home, "config"), "AWS_ACCESS_KEY_ID=", "AWS_SECRET_ACCESS_KEY="}
	if out, errs, code := output(t, run(env, "--profile", "chosen", "composer", "--", "echo", "started")); code != 0 || out != "started\n" {
		t.Errorf("exit code = %d, stdout = %q, stderr = %q", code, out, errs)
	}
}

// Nothing starts without a login, and no message shows what is in COMPOSER_AUTH.
func TestComposerStops(t *testing.T) {
	start := []string{"composer", "--", "touch", "started"}
	for name, tc := range map[string]struct {
		status int
		env    string
		args   []string
		want   string
	}{
		"the login has expired": {http.StatusForbidden, "", start, "sign in to AWS again"},
		"no AWS login":          {http.StatusOK, "AWS_ACCESS_KEY_ID=", start, "sign in to AWS"},
		"not JSON":              {http.StatusOK, "COMPOSER_AUTH=private", start, "isn't a JSON object"},
		"null":                  {http.StatusOK, "COMPOSER_AUTH=null", start, "isn't a JSON object"},
		"a list of logins":      {http.StatusOK, `COMPOSER_AUTH={"bearer":["private"]}`, start, `"bearer" in COMPOSER_AUTH`},
		"no --":                 {http.StatusOK, "", []string{"composer", "touch", "started"}, "a command after --"},
		"no command":            {http.StatusOK, "", []string{"composer", "--"}, "a command after --"},
		"an unknown command":    {http.StatusOK, "", []string{"composer", "--", "no-such-command"}, "no-such-command"},
	} {
		t.Run(name, func(t *testing.T) {
			run, home := helperFor(t, tc.status)
			out, errs, code := output(t, run([]string{tc.env}, tc.args...))
			if code != 1 || out != "" || !strings.Contains(errs, tc.want) || strings.Contains(errs, "private") {
				t.Errorf("exit code = %d, stdout = %q, stderr = %q, want one with %q", code, out, errs, tc.want)
			}
			if _, err := os.Stat(filepath.Join(home, "started")); err == nil {
				t.Error("started the command")
			}
		})
	}
}

// The real Composer, by way of a proxy that stands in for our registry and for
// somebody else's. Only ours gets the login, and Composer never shows it.
func TestComposerLogsInToOurRegistryOnly(t *testing.T) {
	needComposer(t)
	var mu sync.Mutex
	logins := map[string]string{}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		logins[r.URL.Host] = r.Header.Get("Authorization")
		_, _ = fmt.Fprint(w, `{"packages":{"x/`+strings.Split(r.URL.Host, ".")[1]+`":{"1.0.0":{"name":"x/`+strings.Split(r.URL.Host, ".")[1]+`","version":"1.0.0","type":"metapackage"}}}}`)
	}))
	defer proxy.Close()

	run, home := helperFor(t, http.StatusOK)
	write(t, filepath.Join(home, "composer.json"), `{
  "repositories": [{"type": "composer", "url": "http://registry.connectstudios.com"}, {"type": "composer", "url": "http://repo.example.com"}, {"packagist.org": false}],
  "require": {"x/connectstudios": "1.0.0", "x/example": "1.0.0"},
  "config": {"secure-http": false}
}`)
	out, errs, code := output(t, run([]string{"http_proxy=" + proxy.URL, "COMPOSER_HOME=" + filepath.Join(home, "composer")},
		"composer", "--", "composer", "update", "--no-interaction", "-vvv"))
	if code != 0 {
		t.Fatalf("exit code %d\n%s%s", code, out, errs)
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.HasPrefix(logins["registry.connectstudios.com"], "Bearer aws4.") {
		t.Error("our registry got no login")
	}
	if theirs, asked := logins["repo.example.com"]; !asked || theirs != "" {
		t.Errorf("the other registry: asked = %v, got a login = %v", asked, theirs != "")
	}
	// Nor does it stay behind in a file.
	err := filepath.WalkDir(home, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		text, err := os.ReadFile(path)
		if bytes.Contains(text, []byte("aws4.")) {
			t.Errorf("%s has a token in it", path)
		}
		return err
	})
	if err != nil {
		t.Error(err)
	}
}
