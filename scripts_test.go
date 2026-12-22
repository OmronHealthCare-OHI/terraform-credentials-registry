package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestMovingTags(t *testing.T) {
	for name, tc := range map[string]struct{ version, published, want string }{
		"first release":           {"1.0.0", "", "1.0 1 latest"},
		"newest release":          {"1.3.0", "1.2.0 1.3.0", "1.3 1 latest"},
		"numbers, not text":       {"1.10.0", "1.9.0 1.10.0", "1.10 1 latest"},
		"fix for an older minor":  {"1.2.1", "1.2.0 1.3.0 1.2.1", "1.2"},
		"fix for an older major":  {"1.3.1", "1.3.0 2.0.0 1.3.1", "1.3 1"},
		"older than its own line": {"1.2.0", "1.2.1 1.2.0", ""},
		"1.2 is not 1.20":         {"1.2.1", "1.2.0 1.20.0", "1.2"},
		"1 is not 10":             {"1.0.1", "1.0.0 10.0.0", "1.0 1"},
		"other tags don't count":  {"1.0.0", "2.0.0-rc.1 latest 1", "1.0 1 latest"},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command("scripts/moving-tags.sh", tc.version)
			cmd.Stdin = strings.NewReader(strings.ReplaceAll(tc.published, " ", "\n") + "\n")
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(strings.Fields(string(out)), " "); got != tc.want {
				t.Errorf("moves %q, want %q", got, tc.want)
			}
		})
	}
}
