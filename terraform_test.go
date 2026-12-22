package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Installs the real helper and lets the real Terraform use it, against a
// stand-in for two registries: ours and somebody else's.
func TestTerraformUsesTheHelper(t *testing.T) {
	dir := t.TempDir()
	terraform, err := findTerraform(dir)
	if err != nil {
		if os.Getenv("REQUIRE_TERRAFORM") != "" {
			t.Fatalf("REQUIRE_TERRAFORM is set, but terraform doesn't run: %v", err)
		}
		t.Skipf("terraform doesn't run: %v", err)
	}

	var mu sync.Mutex
	logins := map[string][]string{} // path → Authorization headers
	module := archive(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{registry}/x/demo/null/versions", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `{"modules":[{"versions":[{"version":"1.0.0"}]}]}`)
	})
	mux.HandleFunc("GET /{registry}/x/demo/null/1.0.0/download", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Terraform-Get", "/archive/demo.tar.gz")
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /archive/demo.tar.gz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(module) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		logins[r.URL.Path] = append(logins[r.URL.Path], r.Header.Get("Authorization"))
		mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	defer server.Close()

	helper, rc, work := filepath.Join(dir, "download"), filepath.Join(dir, "terraformrc"), filepath.Join(dir, "work")
	write(t, rc, fmt.Sprintf(`host "registry.connectstudios.com" {
  services = { "modules.v1" = "%[1]s/ours/" }
}
host "registry.example.com" {
  services = { "modules.v1" = "%[1]s/other/" }
}
`, server.URL))
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(work, "main.tf"), `module "ours" {
  source  = "registry.connectstudios.com/x/demo/null"
  version = "1.0.0"
}
module "other" {
  source  = "registry.example.com/x/demo/null"
  version = "1.0.0"
}
`)
	command := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = work
		cmd.Env = append(os.Environ(), "HOME="+dir, "TF_CLI_CONFIG_FILE="+rc, "CHECKPOINT_DISABLE=1",
			"AWS_ACCESS_KEY_ID=AKIDEXAMPLE", "AWS_SECRET_ACCESS_KEY=not-a-real-secret", "AWS_SESSION_TOKEN=session")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s %s: %v\n%s", filepath.Base(name), args[0], err, out)
		}
	}
	build := exec.Command("go", "build", "-o", helper, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	command(helper, "install")
	command(terraform, "init", "-backend=false", "-input=false", "-no-color")

	mu.Lock()
	defer mu.Unlock()
	for path, wantLogin := range map[string]bool{
		"/ours/x/demo/null/versions":        true,
		"/ours/x/demo/null/1.0.0/download":  true,
		"/other/x/demo/null/versions":       false,
		"/other/x/demo/null/1.0.0/download": false,
		"/archive/demo.tar.gz":              false,
	} {
		if len(logins[path]) == 0 {
			t.Errorf("%s was never requested", path)
		}
		for _, header := range logins[path] {
			if got := strings.HasPrefix(header, "Bearer aws4."); got != wantLogin || (!wantLogin && header != "") {
				t.Errorf("%s: sent our login = %v, want %v", path, got, wantLogin)
			}
		}
	}
}

// findTerraform wants a real binary: a version manager's wrapper may not work
// with another home directory, which the test needs.
func findTerraform(home string) (string, error) {
	path, err := exec.LookPath("terraform")
	if err != nil {
		return "", err
	}
	cmd := exec.Command(path, "version")
	cmd.Env = append(os.Environ(), "HOME="+home, "CHECKPOINT_DISABLE=1")
	return path, cmd.Run()
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func archive(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	content := []byte("# an empty module\n")
	if err := tw.WriteHeader(&tar.Header{Name: "main.tf", Mode: 0o644, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
