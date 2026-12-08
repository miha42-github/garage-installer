package install

import (
	"context"
	"os"
	"testing"

	"garage-tui/internal/sshexec"
)

// Live tests run only when GARAGE_TUI_LIVE_HOST is set, e.g.
//
//	GARAGE_TUI_LIVE_HOST=linux-node GARAGE_TUI_LIVE_USER=garage go test ./internal/install -run Live -v
//
// They are read-only. The project rule is no SSH/Docker mocks, so this
// is how the check code is exercised against a real node.
func liveClient(t *testing.T) *sshexec.Client {
	t.Helper()
	host := os.Getenv("GARAGE_TUI_LIVE_HOST")
	if host == "" {
		t.Skip("GARAGE_TUI_LIVE_HOST not set")
	}
	c, err := sshexec.NewClient(host, 0, os.Getenv("GARAGE_TUI_LIVE_USER"))
	if err != nil {
		t.Fatalf("connecting: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestLivePreflight(t *testing.T) {
	c := liveClient(t)
	s := Settings{ClusterName: "live-test", Host: c.Host, SSHUser: c.User, Workdir: "~/garage", CapacityGB: 100, GarageVersion: "v2.1.0"}
	facts, checks := Preflight(context.Background(), c, s, Options{})
	for _, ch := range checks {
		t.Logf("%-20s %s  %s", ch.Name, ch.Status, ch.Detail)
		if ch.Fix != "" {
			t.Logf("%-20s      fix: %s", "", ch.Fix)
		}
	}
	t.Logf("facts: %+v", *facts)
	if Blocking(checks) {
		t.Error("preflight has failures")
	}
}

func TestLivePreflightFailures(t *testing.T) {
	c := liveClient(t)
	cases := []struct {
		name  string
		s     Settings
		check string
	}{
		{"missing version", Settings{SSHUser: c.User, Workdir: "~/garage", CapacityGB: 10, GarageVersion: "v0.0.0-does-not-exist"}, "Garage image"},
		{"too much capacity", Settings{SSHUser: c.User, Workdir: "~/garage", CapacityGB: 100000, GarageVersion: "v2.1.0"}, "Disk space"},
		{"non-empty workdir", Settings{SSHUser: c.User, Workdir: "~/.ssh", CapacityGB: 10, GarageVersion: "v2.1.0"}, "Workdir"},
		{"workdir outside home", Settings{SSHUser: c.User, Workdir: "/tmp/garage", CapacityGB: 10, GarageVersion: "v2.1.0"}, "Workdir"},
	}
	for _, tc := range cases {
		_, checks := Preflight(context.Background(), c, tc.s, Options{})
		found := false
		for _, ch := range checks {
			if ch.Name == tc.check {
				found = true
				t.Logf("%-22s %s %s | fix: %s", tc.name, ch.Status, ch.Detail, ch.Fix)
				if ch.Status != Fail {
					t.Errorf("%s: %s = %s, want FAIL", tc.name, tc.check, ch.Status)
				}
			}
		}
		if !found {
			t.Errorf("%s: no %s check", tc.name, tc.check)
		}
	}
}
