package install

import (
	"strings"
	"testing"

	"garage-tui/internal/config"
)

func TestCheckUpgrade(t *testing.T) {
	for _, to := range []string{"v2.1.1", "v2.6.0", "v2.10.0"} {
		if err := CheckUpgrade("v2.1.0", to); err != nil {
			t.Errorf("v2.1.0 → %s: %v", to, err)
		}
	}
	for to, want := range map[string]string{
		"v2.1.0": "already runs", "v2.0.0": "downgraded", "v1.3.0": "major", "v3.0.0": "major",
		"latest": "not a release tag", "v2.6": "not a release tag", "v2.6.0-rc1": "not a release tag",
	} {
		if err := CheckUpgrade("v2.1.0", to); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("v2.1.0 → %s: %v, want %q", to, err, want)
		}
	}
}

func TestSetComposeVersionChangesOnlyTheTag(t *testing.T) {
	before := Compose(ComposeInput{GarageVersion: "v2.1.0", DockerKind: "colima", UID: 501, GID: 20, Hostname: "mac-node-1"})
	after, err := SetComposeVersion(before, "v2.6.0")
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(before, Image+":v2.1.0", Image+":v2.6.0", 1); after != want {
		t.Errorf("got:\n%s", after)
	}
	if v, err := ComposeVersion(after); err != nil || v != "v2.6.0" {
		t.Errorf("version = %q, %v", v, err)
	}
	if _, err := SetComposeVersion("services: {}\n", "v2.6.0"); err == nil {
		t.Error("a file with no image line was accepted")
	}
}

func TestUpgradeSteps(t *testing.T) {
	u := &Upgrade{State: &UpgradeState{To: "v2.6.0"}, Nodes: []*Member{{}, {}}}
	u.Nodes[0].Node.Host, u.Nodes[1].Node.Host = "mac-node-1", "mac-node-2"
	var names []string
	for _, s := range u.Steps() {
		names = append(names, s.Name)
	}
	want := "pull,canary,repair,node:mac-node-1,node:mac-node-2,verify,record"
	if got := strings.Join(names, ","); got != want {
		t.Errorf("steps = %s", got)
	}
}

func TestUpgradeStateMarksUnfinished(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if op := Unfinished("lab"); op != "" {
		t.Fatalf("unfinished = %q", op)
	}
	s := &UpgradeState{Cluster: "lab", From: "v2.1.0", To: "v2.6.0", Done: map[string]bool{"pull": true}}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	got, err := LoadUpgradeState("lab")
	if err != nil || got == nil || got.To != "v2.6.0" || !got.Done["pull"] {
		t.Fatalf("loaded %+v, %v", got, err)
	}
	if op := Unfinished("lab"); op != "upgrade" {
		t.Errorf("unfinished = %q", op)
	}
	if err := got.remove(); err != nil || Unfinished("lab") != "" {
		t.Errorf("remove: %v", err)
	}
}

func TestParseSpace(t *testing.T) {
	need, free, err := parseSpace("992\n373828380\n")
	if err != nil || need != 992 || free != 373828380 {
		t.Errorf("got %d %d %v", need, free, err)
	}
	if _, _, err := parseSpace("du: no such file"); err == nil {
		t.Error("garbage accepted")
	}
}

func TestAdoptedComposeNeedsNoMarker(t *testing.T) {
	wizard := "services:\n  garage:\n    image: " + Image + ":v2.1.0\n"
	own := &Upgrade{Cluster: &config.GarageClusterFile{}}
	if _, err := own.composeVersion(wizard); err == nil {
		t.Error("a garage-tui cluster accepted a compose file it didn't write")
	}
	adopted := &Upgrade{Cluster: &config.GarageClusterFile{AdoptedFrom: AdoptedFromWizard}}
	if v, err := adopted.composeVersion(wizard); err != nil || v != "v2.1.0" {
		t.Errorf("adopted: %q, %v", v, err)
	}
}

func TestSameMounts(t *testing.T) {
	inspect := []byte(`[{"Source":"/s/meta","Destination":"/var/lib/garage/meta"},{"Source":"/s/data","Destination":"/var/lib/garage/data"}]`)
	compose := func(data string) []byte {
		return []byte(`{"services":{"garage":{"volumes":[{"source":"/s/meta","target":"/var/lib/garage/meta"},{"source":"` + data + `","target":"/var/lib/garage/data"}]}}}`)
	}
	if err := SameMounts(inspect, compose("/s/data")); err != nil {
		t.Errorf("matching mounts: %v", err)
	}
	// $HOME resolving elsewhere would start Garage on an empty folder.
	if err := SameMounts(inspect, compose("/root/data")); err == nil {
		t.Error("a different data folder was accepted")
	}
	if err := SameMounts(inspect, []byte(`{"services":{}}`)); err == nil {
		t.Error("a compose file without the service was accepted")
	}
}
