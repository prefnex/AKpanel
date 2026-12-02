package services

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"path/filepath"
	"testing"
)

func useTempClusterDir(t *testing.T) {
	d := t.TempDir()
	old := []string{clusterSecretsDir, clusterCACert, clusterCAKey, clusterSelfCert, clusterSelfKey}
	clusterSecretsDir = d
	clusterCACert, clusterCAKey = filepath.Join(d, "ca.crt"), filepath.Join(d, "ca.key")
	clusterSelfCert, clusterSelfKey = filepath.Join(d, "self.crt"), filepath.Join(d, "self.key")
	t.Cleanup(func() {
		clusterSecretsDir, clusterCACert, clusterCAKey, clusterSelfCert, clusterSelfKey = old[0], old[1], old[2], old[3], old[4]
	})
}

func TestClusterPKI(t *testing.T) {
	useTempClusterDir(t)
	if err := createClusterCA(); err != nil {
		t.Fatal(err)
	}
	pool, ca, err := clusterCAPool()
	if err != nil {
		t.Fatal(err)
	}
	// The primary's own certificate chains to the CA under its role name.
	self, err := tls.LoadX509KeyPair(clusterSelfCert, clusterSelfKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf, _ := x509.ParseCertificate(self.Certificate[0])
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: clusterServerName(clusterPrimaryCN), KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		t.Fatalf("primary cert: %v", err)
	}
	// A node's request is signed as node:<id>, and can never claim the primary's name.
	_, csr, err := newNodeKeyAndCSR()
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := signClusterCSR(csr, "nabc")
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := pem.Decode(certPEM)
	nc, _ := x509.ParseCertificate(blk.Bytes)
	if nc.Subject.CommonName != "node:nabc" {
		t.Fatalf("CN %q", nc.Subject.CommonName)
	}
	if _, err := nc.Verify(x509.VerifyOptions{Roots: pool, DNSName: "nabc.node" + clusterDNSSuffix}); err != nil {
		t.Fatalf("node cert: %v", err)
	}
	if _, err := nc.Verify(x509.VerifyOptions{Roots: pool, DNSName: clusterServerName(clusterPrimaryCN)}); err == nil {
		t.Fatal("node cert accepted as the primary")
	}
	// A certificate from another CA is not trusted.
	other := t.TempDir()
	clusterCACert, clusterCAKey = filepath.Join(other, "ca.crt"), filepath.Join(other, "ca.key")
	clusterSelfCert, clusterSelfKey = filepath.Join(other, "self.crt"), filepath.Join(other, "self.key")
	if err := createClusterCA(); err != nil {
		t.Fatal(err)
	}
	foreign, _ := tls.LoadX509KeyPair(clusterSelfCert, clusterSelfKey)
	fl, _ := x509.ParseCertificate(foreign.Certificate[0])
	if _, err := fl.Verify(x509.VerifyOptions{Roots: pool}); err == nil {
		t.Fatal("certificate of another cluster accepted")
	}
	if len(certFingerprint(ca)) != 64 {
		t.Fatal("fingerprint")
	}
}

func TestJoinCodeParse(t *testing.T) {
	body, _ := json.Marshal(joinCodeBody{Addr: "203.0.113.5:2090", Tok: randomToken(24), FP: randomToken(32)})
	code := "akpj1." + base64.RawURLEncoding.EncodeToString(body)
	jc, err := parseJoinCode("  " + code + "\n")
	if err != nil || jc.Addr != "203.0.113.5:2090" {
		t.Fatalf("%v %+v", err, jc)
	}
	for _, bad := range []string{"", "akpj1.", "akpj1.!!!", "xyz." + code[6:], code[:len(code)-20]} {
		if _, err := parseJoinCode(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestConsumeJoinOnceAndFromItsIP(t *testing.T) {
	useTempClusterDir(t)
	tok := randomToken(24)
	if err := writeJoins([]clusterJoin{{Hash: hashToken(tok), Name: "n1", IP: "198.51.100.7", Expires: 1 << 40}}); err != nil {
		t.Fatal(err)
	}
	if _, err := consumeJoin(tok, "198.51.100.8"); err == nil {
		t.Fatal("accepted from another IP")
	}
	if _, err := consumeJoin(tok, "198.51.100.7"); err != nil {
		t.Fatal(err)
	}
	if _, err := consumeJoin(tok, "198.51.100.7"); err == nil {
		t.Fatal("token used twice")
	}
}
