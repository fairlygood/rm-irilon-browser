package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestKnownHostsTOFU(t *testing.T) {
	path := filepath.Join(t.TempDir(), "irilon", "known_hosts.json")
	kh := NewKnownHosts(path)

	// First use records the fingerprint and accepts it.
	if err := kh.Check("example.com", "aaa"); err != nil {
		t.Fatalf("first use: %v", err)
	}
	if err := kh.Check("example.com", "aaa"); err != nil {
		t.Fatalf("same fingerprint: %v", err)
	}
	// A different fingerprint must be reported, not accepted.
	err := kh.Check("example.com", "bbb")
	var mismatch *knownHostsError
	if !errors.As(err, &mismatch) {
		t.Fatalf("changed fingerprint: got %v, want knownHostsError", err)
	}
	if mismatch.Stored != "aaa" || mismatch.Presented != "bbb" {
		t.Errorf("mismatch details = %+v", mismatch)
	}
	// Trusting the new one replaces the stored value, persistently.
	if err := kh.Trust("example.com", "bbb"); err != nil {
		t.Fatalf("trust: %v", err)
	}
	kh2 := NewKnownHosts(path)
	if err := kh2.Check("example.com", "bbb"); err != nil {
		t.Fatalf("after trust, persisted: %v", err)
	}
	// Different hosts are independent.
	if err := kh2.Check("other.example", "ccc"); err != nil {
		t.Fatalf("other host: %v", err)
	}
}

func TestVerifyCertificateExpiryAndBypass(t *testing.T) {
	b := &GeminiBackend{knownHosts: NewKnownHosts(filepath.Join(t.TempDir(), "kh.json"))}

	valid := testCertificate(t, time.Now().Add(-time.Hour), time.Now().Add(time.Hour))
	if err := b.verifyCertificate("example.com", "fp1", valid, false); err != nil {
		t.Fatalf("valid cert: %v", err)
	}
	// Same fingerprint again is accepted.
	if err := b.verifyCertificate("example.com", "fp1", valid, false); err != nil {
		t.Fatalf("repeat: %v", err)
	}
	// Changed fingerprint asks for confirmation.
	err := b.verifyCertificate("example.com", "fp2", valid, false)
	var mismatch *knownHostsError
	if !errors.As(err, &mismatch) {
		t.Fatalf("changed cert: got %v, want knownHostsError", err)
	}
	// Bypass accepts any fingerprint, even a changed one.
	if err := b.verifyCertificate("example.com", "fp2", valid, true); err != nil {
		t.Fatalf("bypassed: %v", err)
	}
	// Expired certificate is rejected (before TOFU).
	expired := testCertificate(t, time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour))
	if err := b.verifyCertificate("expired.example", "fp3", expired, false); err == nil {
		t.Errorf("expired cert accepted")
	}
}

func testCertificate(t *testing.T, notBefore, notAfter time.Time) *x509.Certificate {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func TestPublicCertificatesStripsSecrets(t *testing.T) {
	certs := []Certificate{{Subject: "s", Fingerprint: "fp", CertPEM: "CERT", KeyPEM: "KEY"}}
	out := publicCertificates(certs)
	if len(out) != 1 || out[0].Fingerprint != "fp" || out[0].Subject != "s" {
		t.Fatalf("metadata lost: %+v", out)
	}
	if out[0].CertPEM != "" || out[0].KeyPEM != "" {
		t.Errorf("PEM not stripped: %+v", out[0])
	}
	if certs[0].CertPEM != "CERT" {
		t.Errorf("publicCertificates mutated its input")
	}
}

func TestWriteFileAtomicReplacesAndCleansUp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := writeFileAtomic(path, []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, []byte("two"), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "two" {
		t.Fatalf("content = %q, err = %v", data, err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("temp files left behind: %v", entries)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestCorruptSettingsFileRecovers(t *testing.T) {
	home := setupHome(t)
	configDir := filepath.Join(home, ".config", "irilon")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(configDir, "settings.json")
	if err := os.WriteFile(settingsPath, []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}

	sm, err := NewSettingsManager()
	if err != nil {
		t.Fatalf("NewSettingsManager with corrupt file: %v", err)
	}
	s, err := sm.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings after recovery: %v", err)
	}
	if s.Homepage != "gemini://geminiprotocol.net/" {
		t.Errorf("homepage = %q, want default", s.Homepage)
	}
	// The corrupt copy is kept for inspection.
	entries, _ := os.ReadDir(configDir)
	kept := false
	for _, e := range entries {
		if len(e.Name()) > len("settings.json.corrupt-") && e.Name()[:len("settings.json.corrupt-")] == "settings.json.corrupt-" {
			kept = true
		}
	}
	if !kept {
		t.Errorf("corrupt settings backup not kept: %v", entries)
	}
}

func TestCorruptCertificatesFileRecovers(t *testing.T) {
	home := setupHome(t)
	configDir := filepath.Join(home, ".config", "irilon")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "certificates.json"), []byte("{"+`"bad"`), 0600); err != nil {
		t.Fatal(err)
	}

	cm, err := NewCertificateManager()
	if err != nil {
		t.Fatalf("NewCertificateManager with corrupt file: %v", err)
	}
	certs, err := cm.ListCertificates()
	if err != nil {
		t.Fatalf("ListCertificates after recovery: %v", err)
	}
	if len(certs) != 0 {
		t.Errorf("certs = %+v, want empty", certs)
	}
}
