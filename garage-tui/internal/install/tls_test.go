package install

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"os"
	"strings"
	"testing"

	"garage-tui/internal/config"
)

// A client that trusts only the cluster's authority accepts a node's
// certificate by name and by address, and nothing else.
func TestIssuedCertificates(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ca, err := EnsureCA("lab")
	if err != nil {
		t.Fatal(err)
	}
	again, err := EnsureCA("lab")
	if err != nil || string(again.CertPEM) != string(ca.CertPEM) {
		t.Fatal("the authority was replaced on a second run", err)
	}
	if st, err := os.Stat(strings.TrimSuffix(ca.Path, "crt") + "key"); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatal("the authority's key must be private", err)
	}
	certPEM, keyPEM, err := again.Issue(certNames("mac-node-1", "192.0.2.10", []string{"s3.example.test", "mac-node-1"}))
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(ca.CertPEM)
	for _, name := range []string{"mac-node-1", "192.0.2.10", "localhost", "127.0.0.1", "s3.example.test"} {
		if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: name}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "mac-node-2"}); err == nil {
		t.Error("accepted for another node's name")
	}
	if days := leaf.NotAfter.Sub(leaf.NotBefore).Hours() / 24; days > 826 {
		t.Errorf("valid %v days: Apple platforms reject that", days)
	}
}

func TestTLSFiles(t *testing.T) {
	c := TLSCompose(3443, 501, 20, false)
	for _, want := range []string{tlsMarker, `user: "501:20"`, `"3443:3443"`, "host-gateway"} {
		if !strings.Contains(c, want) {
			t.Errorf("compose lacks %q:\n%s", want, c)
		}
	}
	if strings.Contains(TLSCompose(3443, 501, 20, true), "user:") {
		t.Error("rootless Docker must not set a user")
	}
	f := Caddyfile(3443, "mac-node-1")
	for _, want := range []string{":3443 {", "default_sni mac-node-1", "host.docker.internal:3900"} {
		if !strings.Contains(f, want) {
			t.Errorf("Caddyfile lacks %q:\n%s", want, f)
		}
	}
	// Rewriting Host would break request signatures.
	if strings.Contains(f, "header_up") {
		t.Error("the Host header must pass through")
	}
}

// Refusals happen before anything is contacted.
func TestTLSRefusals(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	one := &config.GarageClusterFile{ClusterName: "one", Nodes: []config.Node{{Name: "one", Host: "mac-node-1", SSHUser: "garage", Workdir: "/Users/garage/garage"}}}
	if _, err := config.SaveNew(one); err != nil {
		t.Fatal(err)
	}
	for name, o := range map[string]TLSOptions{
		"no cluster":    {},
		"legacy":        {Cluster: "legacy"},
		"garage's port": {Cluster: "one", Port: 3900},
		"bad name":      {Cluster: "one", Names: []string{"a b;rm"}},
	} {
		if _, ok := RunTLS(context.Background(), o, strings.NewReader(""), io.Discard).(UsageError); !ok {
			t.Errorf("%s: not refused", name)
		}
	}
}
