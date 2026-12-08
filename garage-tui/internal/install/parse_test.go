package install

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// Fixtures in testdata/linux-system were captured from linux-node
// (Ubuntu 24.04, system Docker 29.10.1) during M0 on 2026-12-07. Tailnet
// IPs in ss.txt were replaced with placeholders; nothing else was edited.
func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "linux-system", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParseUname(t *testing.T) {
	p, err := parseUname(fixture(t, "uname.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if p != (Platform{OS: "linux", Arch: "amd64"}) {
		t.Errorf("got %+v", p)
	}
}

func TestNormalizeArch(t *testing.T) {
	for in, want := range map[string]string{"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64", "riscv64": "riscv64"} {
		if got := NormalizeArch(in); got != want {
			t.Errorf("NormalizeArch(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseID(t *testing.T) {
	id, err := parseID(fixture(t, "id.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if id.UID != 1004 || id.GID != 1004 || !reflect.DeepEqual(id.Groups, []string{"garage", "users", "docker"}) {
		t.Errorf("got %+v", id)
	}
	if p := id.privileged(); len(p) != 0 {
		t.Errorf("privileged = %v, want none", p)
	}
	admin := Identity{Groups: []string{"garage", "sudo", "docker"}}
	if p := admin.privileged(); !reflect.DeepEqual(p, []string{"sudo"}) {
		t.Errorf("privileged = %v, want [sudo]", p)
	}
}

func TestParseDockerInfo(t *testing.T) {
	info, err := parseDockerInfo(fixture(t, "docker-info.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.ServerVersion != "29.10.1" || NormalizeArch(info.Architecture) != "amd64" {
		t.Errorf("got %+v", info)
	}
	if k := info.Kind(false); k != "system" {
		t.Errorf("Kind = %q, want system", k)
	}
	rootless := DockerInfo{ServerVersion: "x", SecurityOptions: []string{"name=seccomp,profile=builtin", "name=rootless", "name=cgroupns"}}
	if k := rootless.Kind(false); k != "rootless" {
		t.Errorf("Kind = %q, want rootless", k)
	}
	if k := info.Kind(true); k != "colima" {
		t.Errorf("Kind = %q, want colima", k)
	}
}

func TestManifestPlatforms(t *testing.T) {
	ps, err := manifestPlatforms(fixture(t, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"linux/amd64": true, "linux/arm64": true}
	found := 0
	for _, p := range ps {
		if want[p] {
			found++
		}
	}
	if found != 2 {
		t.Errorf("platforms = %v, want linux/amd64 and linux/arm64 among them", ps)
	}
}

func TestListeningPorts(t *testing.T) {
	ports := listeningPorts(fixture(t, "ss.txt"))
	for _, p := range []int{22, 53, 59371, 60635} {
		if !ports[p] {
			t.Errorf("port %d not detected", p)
		}
	}
	for _, p := range []int{3900, 3901, 3902, 3903} {
		if ports[p] {
			t.Errorf("port %d wrongly detected", p)
		}
	}
}

func TestDfAvailable(t *testing.T) {
	kib, err := dfAvailableKiB(fixture(t, "df.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if kib != 1753948712 {
		t.Errorf("kib = %d", kib)
	}
}

func TestHighestRelease(t *testing.T) {
	tags := []string{"0ed12c39962dd0d8481f5d9152663631cc20f4bb", "v2.5.0", "v2.6.0", "v2.4.1", "v1.3.1", "v2.10.0-rc1", "v2.10.0", "latest"}
	if got := highestRelease(tags); got != "v2.10.0" {
		t.Errorf("got %q, want v2.10.0 (numeric, not string, ordering; pre-releases ignored)", got)
	}
	if got := highestRelease([]string{"latest", "abc"}); got != "" {
		t.Errorf("got %q, want empty", got)
	}
}

// darwin-colima/netstat.txt is `netstat -an -p tcp` (LISTEN lines) from
// mac-node-1 as the garage user; LAN and link-local addresses replaced.
func TestListeningPortsDarwin(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "darwin-colima", "netstat.txt"))
	if err != nil {
		t.Fatal(err)
	}
	ports := listeningPortsDarwin(string(b))
	// *.8000 belongs to another user: netstat shows it, lsof wouldn't.
	for _, p := range []int{22, 53, 8000, 8021, 59157, 59636} {
		if !ports[p] {
			t.Errorf("port %d not detected", p)
		}
	}
	for _, p := range []int{3900, 3901, 3902, 3903} {
		if ports[p] {
			t.Errorf("port %d wrongly detected", p)
		}
	}
	extra := listeningPortsDarwin("tcp4  0  0  192.0.2.10.22   192.0.2.11.5000   ESTABLISHED\nudp4  0  0  *.3901  *.*\ntcp4  0  0  *.3903  *.*  LISTEN\n")
	if extra[22] || extra[3901] || !extra[3903] {
		t.Errorf("got %v, want only 3903 (no ESTABLISHED, no udp)", extra)
	}
}
