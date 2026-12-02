package services

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Cluster PKI. The primary owns a private certificate authority; every server of the
// cluster (the primary too) gets a certificate from it, and all cluster traffic is mutual
// TLS checked against that CA only. Certificates name a role, not an address, so a server
// can change its IP: CN "primary" or "node:<id>", with the matching DNS name
// "primary.akpanel-cluster" / "<id>.node.akpanel-cluster" as the TLS server name.

// Variables (not constants) so tests can point them at a temporary folder.
var (
	clusterSecretsDir = "/etc/akpanel/secrets/cluster"
	clusterCACert     = clusterSecretsDir + "/ca.crt"
	clusterCAKey      = clusterSecretsDir + "/ca.key"
	clusterSelfCert   = clusterSecretsDir + "/self.crt"
	clusterSelfKey    = clusterSecretsDir + "/self.key"
)

const (
	clusterPrimaryCN = "primary"
	clusterDNSSuffix = ".akpanel-cluster"
)

func clusterServerName(cn string) string {
	if cn == clusterPrimaryCN {
		return "primary" + clusterDNSSuffix
	}
	return strings.TrimPrefix(cn, "node:") + ".node" + clusterDNSSuffix
}

func newECKey() (*ecdsa.PrivateKey, error) { return ecdsa.GenerateKey(elliptic.P256(), rand.Reader) }

func serialNumber() *big.Int {
	n, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	return n
}

func writePEM(path, kind string, der []byte, mode os.FileMode) error {
	_ = os.MkdirAll(filepath.Dir(path), 0700)
	b := pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der})
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func writeECKey(path string, k *ecdsa.PrivateKey) error {
	der, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return err
	}
	return writePEM(path, "EC PRIVATE KEY", der, 0600)
}

func readCert(path string) (*x509.Certificate, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, fmt.Errorf("%s: no certificate", path)
	}
	return x509.ParseCertificate(blk.Bytes)
}

func readECKey(path string) (*ecdsa.PrivateKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return nil, fmt.Errorf("%s: no key", path)
	}
	return x509.ParseECPrivateKey(blk.Bytes)
}

func certFingerprint(c *x509.Certificate) string {
	sum := sha256.Sum256(c.Raw)
	return hex.EncodeToString(sum[:])
}

// createClusterCA makes the CA and the primary's own certificate.
func createClusterCA() error {
	key, err := newECKey()
	if err != nil {
		return err
	}
	tpl := &x509.Certificate{
		SerialNumber:          serialNumber(),
		Subject:               pkix.Name{CommonName: "AKpanel cluster CA", Organization: []string{"AKpanel"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(20, 0, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		MaxPathLenZero:        true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	if err := writeECKey(clusterCAKey, key); err != nil {
		return err
	}
	if err := writePEM(clusterCACert, "CERTIFICATE", der, 0644); err != nil {
		return err
	}
	selfKey, err := newECKey()
	if err != nil {
		return err
	}
	certDER, err := signClusterCert(&selfKey.PublicKey, clusterPrimaryCN)
	if err != nil {
		return err
	}
	if err := writeECKey(clusterSelfKey, selfKey); err != nil {
		return err
	}
	return writePEM(clusterSelfCert, "CERTIFICATE", certDER, 0644)
}

// signClusterCert issues a server+client certificate for cn with the CA.
func signClusterCert(pub any, cn string) ([]byte, error) {
	ca, err := readCert(clusterCACert)
	if err != nil {
		return nil, err
	}
	caKey, err := readECKey(clusterCAKey)
	if err != nil {
		return nil, err
	}
	tpl := &x509.Certificate{
		SerialNumber: serialNumber(),
		Subject:      pkix.Name{CommonName: cn, Organization: []string{"AKpanel cluster"}},
		DNSNames:     []string{clusterServerName(cn)},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	return x509.CreateCertificate(rand.Reader, tpl, ca, pub, caKey)
}

// signClusterCSR checks a node's request and issues its certificate.
func signClusterCSR(csrPEM []byte, nodeID string) ([]byte, error) {
	blk, _ := pem.Decode(csrPEM)
	if blk == nil || blk.Type != "CERTIFICATE REQUEST" {
		return nil, fmt.Errorf("no certificate request")
	}
	csr, err := x509.ParseCertificateRequest(blk.Bytes)
	if err != nil {
		return nil, err
	}
	if err := csr.CheckSignature(); err != nil {
		return nil, err
	}
	der, err := signClusterCert(csr.PublicKey, "node:"+nodeID)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), nil
}

// newNodeKeyAndCSR is the joining server's side.
func newNodeKeyAndCSR() (*ecdsa.PrivateKey, []byte, error) {
	key, err := newECKey()
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "akpanel-node"}}, key)
	if err != nil {
		return nil, nil, err
	}
	return key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}), nil
}

func clusterCAPool() (*x509.CertPool, *x509.Certificate, error) {
	ca, err := readCert(clusterCACert)
	if err != nil {
		return nil, nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	return pool, ca, nil
}

// clusterSelfTLS is this server's certificate with the CA appended (so a joining server
// can check it against the fingerprint in its join code).
func clusterSelfTLS() (tls.Certificate, error) {
	c, err := tls.LoadX509KeyPair(clusterSelfCert, clusterSelfKey)
	if err != nil {
		return c, err
	}
	if ca, err := readCert(clusterCACert); err == nil {
		c.Certificate = append(c.Certificate, ca.Raw)
	}
	return c, nil
}

// peerCN returns the common name of a verified client certificate ("" if none).
func peerCN(st *tls.ConnectionState) string {
	if st == nil || len(st.VerifiedChains) == 0 || len(st.VerifiedChains[0]) == 0 {
		return ""
	}
	return st.VerifiedChains[0][0].Subject.CommonName
}
