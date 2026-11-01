package web

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// O32 (security review, 11 November): the owner ruled on 3 November for
// name-constrained CAs only. A phone that installs a CA with no name
// constraints trusts it for every site, so whoever reads ca.key could
// intercept that phone's traffic to a bank. Every CA this code makes is
// constrained, critically, to the names it was given and to the private and
// local address ranges (a new LAN address must not need a new CA on the
// phone), plus any public address it was given.

func loadCACert(t *testing.T, d CADir) *x509.Certificate {
	t.Helper()
	b, err := d.CAPEM()
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := pem.Decode(b)
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestTheCAIsNameConstrainedCritically(t *testing.T) {
	d, _ := initCA(t)
	ca := loadCACert(t, d)
	if !ca.PermittedDNSDomainsCritical {
		t.Fatal("the name constraints are not critical")
	}
	if got := strings.Join(ca.PermittedDNSDomains, ","); got != "localhost,box.tail1234.ts.net" {
		t.Errorf("permitted names: %s", got)
	}
	var ranges []string
	for _, n := range ca.PermittedIPRanges {
		ranges = append(ranges, n.String())
	}
	want := "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,100.64.0.0/10,127.0.0.0/8,::1/128,fc00::/7"
	if got := strings.Join(ranges, ","); got != want {
		t.Errorf("permitted ranges: %s, want %s", got, want)
	}
}

// A public address the CA is given is permitted on its own, not its range.
func TestAPublicAddressIsPermittedAlone(t *testing.T) {
	d := CADir{Path: filepath.Join(t.TempDir(), "ca")}
	if _, err := d.Init([]string{"box"}, []net.IP{net.ParseIP("203.0.113.7")}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ca := loadCACert(t, d)
	last := ca.PermittedIPRanges[len(ca.PermittedIPRanges)-1].String()
	if last != "203.0.113.7/32" {
		t.Errorf("the public address is permitted as %s", last)
	}
}

// What the constraint is for: a certificate the CA's key signs for another
// site does not verify.
func TestALeafForAnotherSiteDoesNotVerify(t *testing.T) {
	d, _ := initCA(t)
	caCert, caKey, err := d.loadCA()
	if err != nil {
		t.Fatal(err)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		Subject:      pkix.Name{CommonName: "bank.example"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"bank.example"},
		IPAddresses:  []net.IP{net.ParseIP("198.51.100.9")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	evil, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	if _, err := evil.Verify(x509.VerifyOptions{Roots: pool}); err == nil {
		t.Fatal("a certificate for another site verified against the phone's CA")
	}
}

// A CA made before this change, with no name constraints, is refused: the
// owner's ruling, and the message says what to do.
func TestInitRefusesACAWithNoNameConstraints(t *testing.T) {
	d := CADir{Path: filepath.Join(t.TempDir(), "ca")}
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "old CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true,
	}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	keyDER, _ := x509.MarshalPKCS8PrivateKey(key)
	if err := writePEM(d.file("ca.crt"), "CERTIFICATE", der, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writePEM(d.file("ca.key"), "PRIVATE KEY", keyDER, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := d.Init([]string{"localhost"}, nil, time.Now())
	if err == nil || !strings.Contains(err.Error(), "can sign for any site") || !strings.Contains(err.Error(), "Move "+d.Path+" aside") {
		t.Fatalf("got %v", err)
	}
	if _, statErr := os.Stat(d.file("leaf.crt")); statErr == nil {
		t.Fatal("a leaf was issued by a CA with no name constraints")
	}
}

// A name the CA does not cover is refused, not issued into a leaf the phone
// would reject.
func TestInitRefusesANameTheCADoesNotCover(t *testing.T) {
	d, _ := initCA(t)
	_, err := d.Init([]string{"other.example"}, nil, time.Now())
	if err == nil || !strings.Contains(err.Error(), "does not cover other.example") {
		t.Fatalf("got %v", err)
	}
	// A name under a permitted one, and a new private address, are covered.
	if _, err := d.Init([]string{"api.box.tail1234.ts.net"}, []net.IP{net.ParseIP("192.168.4.20")}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// A new public address is not.
	_, err = d.Init([]string{"localhost"}, []net.IP{net.ParseIP("203.0.113.8")}, time.Now())
	if err == nil || !strings.Contains(err.Error(), "does not cover 203.0.113.8") {
		t.Fatalf("got %v", err)
	}
}

// Security review, on O32: a CA made with addresses only had no DNS constraint, and in
// X.509 no DNS constraint means any name. Such a CA permits only the
// reserved name "invalid", so a certificate for a real name fails.
func TestAnAddressOnlyCAPermitsNoName(t *testing.T) {
	d := CADir{Path: filepath.Join(t.TempDir(), "ca")}
	if _, err := d.Init(nil, []net.IP{net.ParseIP("192.168.1.5")}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ca := loadCACert(t, d)
	if got := strings.Join(ca.PermittedDNSDomains, ","); got != "invalid" {
		t.Fatalf("permitted names: %q", got)
	}
	caCert, caKey, err := d.loadCA()
	if err != nil {
		t.Fatal(err)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	for _, name := range []string{"bank.example", "localhost", "box.local"} {
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(9), Subject: pkix.Name{CommonName: name},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			DNSNames: []string{name},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := x509.ParseCertificate(der)
		pool := x509.NewCertPool()
		pool.AddCert(caCert)
		if _, err := c.Verify(x509.VerifyOptions{Roots: pool}); err == nil {
			t.Errorf("a certificate for %s verified against an address-only CA", name)
		}
	}
}

// A CA with only one of the two constraints still signs for any name or any
// address, so Init refuses it.
func TestInitRefusesACAMissingEitherConstraint(t *testing.T) {
	for _, half := range []struct {
		name string
		set  func(*x509.Certificate)
	}{
		{"names only", func(c *x509.Certificate) { c.PermittedDNSDomains = []string{"localhost"} }},
		{"addresses only", func(c *x509.Certificate) {
			_, n, _ := net.ParseCIDR("10.0.0.0/8")
			c.PermittedIPRanges = []*net.IPNet{n}
		}},
	} {
		d := CADir{Path: filepath.Join(t.TempDir(), "ca")}
		if err := os.MkdirAll(d.Path, 0o700); err != nil {
			t.Fatal(err)
		}
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "half CA"},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true,
			PermittedDNSDomainsCritical: true,
		}
		half.set(tmpl)
		der, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		keyDER, _ := x509.MarshalPKCS8PrivateKey(key)
		_ = writePEM(d.file("ca.crt"), "CERTIFICATE", der, 0o644)
		_ = writePEM(d.file("ca.key"), "PRIVATE KEY", keyDER, 0o600)
		_, err := d.Init([]string{"localhost"}, []net.IP{net.ParseIP("10.1.2.3")}, time.Now())
		if err == nil || !strings.Contains(err.Error(), "can sign for any site") {
			t.Errorf("%s: got %v", half.name, err)
		}
	}
}
