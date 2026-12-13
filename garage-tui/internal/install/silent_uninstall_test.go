package install

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"garage-tui/internal/config"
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

// A node that can't be reached fails the run, is named, and is left alone.
func TestUninstallUnreachableNodes(t *testing.T) {
	cfg := &config.GarageClusterFile{ClusterName: "lab", Nodes: []config.Node{
		{Host: "mac-node-1", Workdir: "/Users/garage/garage"}, {Host: "mac-node-2", Workdir: "/Users/garage/garage"}}}
	var lines []string
	u := &Uninstaller{Cluster: cfg, Log: func(s string) { lines = append(lines, s) }, Nodes: []UninstallNode{
		{Node: cfg.Nodes[0], Err: errors.New("no route to host")}, {Node: cfg.Nodes[1], Err: errors.New("timed out")}}}
	for name, f := range map[string]func(context.Context) error{"stop": u.Stop, "delete": u.DeleteData} {
		err := f(context.Background())
		if err == nil || !strings.Contains(err.Error(), "mac-node-1") || !strings.Contains(err.Error(), "mac-node-2") {
			t.Errorf("%s: err = %v, want both nodes named", name, err)
		}
	}
	if got := strings.Join(lines, "\n"); !strings.Contains(got, "mac-node-2: NOT done: can't connect: timed out") {
		t.Errorf("log:\n%s", got)
	}
	// A node missing from the list must not be silently skipped.
	u.Nodes = u.Nodes[:1]
	if err := u.Stop(context.Background()); err == nil {
		t.Error("one connection for two nodes was accepted")
	}
}

// An unfinished add-node blocks uninstall before anything is contacted.
func TestUninstallRefusesUnfinishedAddNode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := &config.GarageClusterFile{ClusterName: "lab", Nodes: []config.Node{{Host: "mac-node-1", SSHUser: "garage", Workdir: "/w"}}}
	if _, err := config.SaveNew(cfg); err != nil {
		t.Fatal(err)
	}
	st := &AddNodeState{Cluster: "lab", Done: map[string]bool{}}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := RunSilentUninstall(context.Background(), UninstallOptions{Cluster: "lab"}, &out)
	if err == nil || !strings.Contains(err.Error(), "unfinished add-node") || out.Len() != 0 {
		t.Errorf("err = %v, output %q", err, out.String())
	}
}
