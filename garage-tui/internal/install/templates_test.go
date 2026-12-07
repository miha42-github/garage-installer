package install

import (
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files")

func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("%v (run with -update to create)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from golden file:\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

// Fake, obviously-not-real secrets: never put real ones in fixtures
// (docs/FAQ.md).
var fakeSecrets = Secrets{
	RPCSecret:    "1111111111111111111111111111111111111111111111111111111111111111",
	AdminToken:   "2222222222222222222222222222222222222222222222222222222222222222",
	MetricsToken: "3333333333333333333333333333333333333333333333333333333333333333",
}

func TestGarageToml_SingleNode(t *testing.T) {
	golden(t, "single.garage.toml", GarageToml(TomlInput{ReplicationFactor: 1, RPCPublicAddr: "100.64.0.1:3901", Secrets: fakeSecrets}))
}

func TestCompose_System(t *testing.T) {
	golden(t, "system.docker-compose.yml", Compose(ComposeInput{GarageVersion: "v2.1.0", DockerKind: "system", UID: 1004, GID: 1004}))
}

func TestCompose_RootlessHasNoUserLine(t *testing.T) {
	got := Compose(ComposeInput{GarageVersion: "v2.1.0", DockerKind: "rootless", UID: 1004, GID: 1004})
	if regexp.MustCompile(`(?m)^\s*user:`).MatchString(got) {
		t.Errorf("rootless compose has a user: line:\n%s", got)
	}
}

func TestNewSecrets(t *testing.T) {
	a, err := NewSecrets()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewSecrets()
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, s := range []string{a.RPCSecret, a.AdminToken, a.MetricsToken} {
		if !hex64.MatchString(s) {
			t.Errorf("secret %q is not 32 bytes of hex", s)
		}
	}
	if a.RPCSecret == b.RPCSecret || a.RPCSecret == a.AdminToken {
		t.Error("secrets are not unique")
	}
}
