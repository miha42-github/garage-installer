package install

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSilentUninstallRefusals(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		name string
		o    UninstallOptions
		want string
	}{
		{"no cluster", UninstallOptions{}, "--cluster is required"},
		{"legacy", UninstallOptions{Cluster: "legacy"}, "can't be uninstalled here"},
		{"delete without confirm", UninstallOptions{Cluster: "lab", DeleteData: true}, "--confirm lab"},
		{"delete with wrong confirm", UninstallOptions{Cluster: "lab", DeleteData: true, Confirm: "lab2"}, "--confirm lab"},
		{"confirm without delete", UninstallOptions{Cluster: "lab", Confirm: "lab"}, "only goes with --delete-data"},
		{"bad name", UninstallOptions{Cluster: "../config"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			err := RunSilentUninstall(context.Background(), tc.o, &out)
			var ue UsageError
			if !errors.As(err, &ue) {
				t.Fatalf("got %v, want a UsageError (exit 2)", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q doesn't mention %q", err, tc.want)
			}
			if out.Len() != 0 {
				t.Errorf("a refused command printed output: %q", out.String())
			}
		})
	}
}

// A refusal must come before any look at the cluster or the network.
func TestSilentUninstallUnknownAndDone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".garage-installer", "clusters")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err := RunSilentUninstall(context.Background(), UninstallOptions{Cluster: "lab"}, &out)
	if err == nil || errors.As(err, new(UsageError)) || !strings.Contains(err.Error(), `no cluster named "lab"`) {
		t.Fatalf("unknown cluster: got %v, want a plain error naming it", err)
	}

	// After a successful uninstall only the archived file is left: a rerun is a no-op.
	if err := os.WriteFile(filepath.Join(dir, "lab.json.uninstalled-2026-12-09T010203"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := RunSilentUninstall(context.Background(), UninstallOptions{Cluster: "lab"}, &out); err != nil {
		t.Fatalf("rerun after success: %v", err)
	}
	if !strings.Contains(out.String(), "already uninstalled") {
		t.Errorf("output %q doesn't say it was already uninstalled", out.String())
	}
}
