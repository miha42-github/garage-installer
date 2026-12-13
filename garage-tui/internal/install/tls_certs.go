package install

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"

	"garage-tui/internal/config"
)

// The certificates for a cluster's HTTPS proxies. The authority's key stays
// on this computer; a node only ever gets its own certificate and key.

const (
	caLifetime = 10 * 365 * 24 * time.Hour
	// Apple platforms reject server certificates valid for longer than this,
	// private authorities included.
	certLifetime = 825 * 24 * time.Hour
)

// CA signs a cluster's node certificates.
type CA struct {
	Cert    *x509.Certificate
	key     *ecdsa.PrivateKey
	CertPEM []byte
	Path    string // the certificate, to hand to clients
}

func caDir(cluster string) (string, error) {
	if _, err := config.ClusterPath(cluster); err != nil { // validates the name
		return "", err
	}
	base, err := config.BaseDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "tls", cluster), nil
}

func serial() (*big.Int, error) { return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128)) }

func pemBlock(kind string, der []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der})
}

// LoadCA returns the cluster's authority, or (nil, nil) when there is none.
func LoadCA(cluster string) (*CA, error) {
	dir, err := caDir(cluster)
	if err != nil {
		return nil, err
	}
	certPEM, err := os.ReadFile(filepath.Join(dir, "ca.crt"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	keyPEM, err := os.ReadFile(filepath.Join(dir, "ca.key"))
	if err != nil {
		return nil, err
	}
	cb, _ := pem.Decode(certPEM)
	kb, _ := pem.Decode(keyPEM)
	if cb == nil || kb == nil {
		return nil, fmt.Errorf("%s: not a PEM certificate and key", dir)
	}
	cert, err := x509.ParseCertificate(cb.Bytes)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParseECPrivateKey(kb.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%s: unreadable key", dir)
	}
	return &CA{Cert: cert, key: key, CertPEM: certPEM, Path: filepath.Join(dir, "ca.crt")}, nil
}

// EnsureCA loads the cluster's authority, creating it the first time, so
// that clients which already trust it keep working.
func EnsureCA(cluster string) (*CA, error) {
	if ca, err := LoadCA(cluster); err != nil || ca != nil {
		return ca, err
	}
	dir, err := caDir(cluster)
	if err != nil {
		return nil, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	n, err := serial()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber: n, Subject: pkix.Name{CommonName: "garage-tui " + cluster + " CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(caLifetime),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	// The key first: a certificate without its key would be kept forever.
	if err := writeLocalSecret(filepath.Join(dir, "ca.key"), pemBlock("EC PRIVATE KEY", keyDER)); err != nil {
		return nil, err
	}
	if err := writeLocalSecret(filepath.Join(dir, "ca.crt"), pemBlock("CERTIFICATE", der)); err != nil {
		return nil, err
	}
	return LoadCA(cluster)
}

// Issue makes a server certificate and key for the given names and
// addresses, both PEM.
func (ca *CA) Issue(names []string) (certPEM, keyPEM []byte, err error) {
	if len(names) == 0 {
		return nil, nil, errors.New("a certificate needs a name")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	n, err := serial()
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber: n, Subject: pkix.Name{CommonName: names[0]},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(certLifetime),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	for _, name := range names {
		if ip := net.ParseIP(name); ip != nil {
			tpl.IPAddresses = append(tpl.IPAddresses, ip)
		} else {
			tpl.DNSNames = append(tpl.DNSNames, name)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.Cert, &key.PublicKey, ca.key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pemBlock("CERTIFICATE", der), pemBlock("EC PRIVATE KEY", keyDER), nil
}
