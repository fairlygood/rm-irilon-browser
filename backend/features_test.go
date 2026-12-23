package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPageCacheRoundTrip(t *testing.T) {
	pc := NewPageCache(t.TempDir())
	if _, _, ok := pc.Get("gemini://example.com/"); ok {
		t.Fatalf("empty cache returned a hit")
	}
	pc.Put("gemini://example.com/", "# Hello\nbody", false)
	content, plain, ok := pc.Get("gemini://example.com/")
	if !ok || content != "# Hello\nbody" || plain {
		t.Fatalf("Get = %q plain=%v ok=%v", content, plain, ok)
	}
	pc.Put("gemini://example.com/notes.txt", "plain text", true)
	content, plain, ok = pc.Get("gemini://example.com/notes.txt")
	if !ok || content != "plain text" || !plain {
		t.Fatalf("plain page = %q plain=%v ok=%v", content, plain, ok)
	}
	// Oversized pages are not cached.
	big := make([]byte, maxCachedPageSize+1)
	pc.Put("gemini://example.com/big", string(big), false)
	if _, _, ok := pc.Get("gemini://example.com/big"); ok {
		t.Errorf("oversized page was cached")
	}
}

func TestPageCacheCorruptFileIgnored(t *testing.T) {
	dir := t.TempDir()
	pc := NewPageCache(dir)
	pc.Put("gemini://example.com/", "content", false)
	path := pc.pathFor("gemini://example.com/")
	if err := os.WriteFile(path, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := pc.Get("gemini://example.com/"); ok {
		t.Errorf("corrupt cache entry returned a hit")
	}
}

func TestSessionStoreRoundTripAndCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	ss := NewSessionStore(path)
	if got := ss.Load(); len(got.History) != 0 || got.HistoryIndex != -1 || got.LastShownURL != "" {
		t.Errorf("missing session = %+v", got)
	}
	want := Session{
		History:      []string{"gemini://a/", "gemini://b/"},
		HistoryIndex: 1,
		LastShownURL: "gemini://b/",
	}
	if err := ss.Save(want); err != nil {
		t.Fatal(err)
	}
	got := NewSessionStore(path).Load()
	if len(got.History) != 2 || got.HistoryIndex != 1 || got.LastShownURL != "gemini://b/" {
		t.Errorf("loaded session = %+v", got)
	}
	// Out-of-range index is repaired on load.
	bad, _ := json.Marshal(Session{History: []string{"gemini://a/"}, HistoryIndex: 7})
	os.WriteFile(path, bad, 0600)
	if got := ss.Load(); got.HistoryIndex != 0 {
		t.Errorf("index repair = %d, want 0", got.HistoryIndex)
	}
	// Corrupt file loads as an empty session.
	os.WriteFile(path, []byte("{nope"), 0600)
	if got := ss.Load(); len(got.History) != 0 {
		t.Errorf("corrupt session = %+v", got)
	}
}

func TestNormalizeSessionTrimsHistory(t *testing.T) {
	history := make([]string, 250)
	for i := range history {
		history[i] = "gemini://page/"
	}
	got := normalizeSession(Session{History: history, HistoryIndex: 240})
	if len(got.History) != 200 {
		t.Fatalf("history len = %d, want 200", len(got.History))
	}
	if got.HistoryIndex != 190 {
		t.Errorf("index = %d, want 190", got.HistoryIndex)
	}
}

func TestGenerateCertificateUsesECDSA(t *testing.T) {
	setupHome(t)
	cm, err := NewCertificateManager()
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	cert, err := cm.GenerateCertificate("tester")
	if err != nil {
		t.Fatalf("GenerateCertificate: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("key generation unexpectedly slow: %v", time.Since(start))
	}
	if cert.Fingerprint == "" || cert.KeyPEM == "" || cert.CertPEM == "" {
		t.Fatalf("incomplete certificate: %+v", cert)
	}
	b := &GeminiBackend{certificateManager: cm}
	tlsCert, err := b.loadCertificateByFingerprint(cert.Fingerprint)
	if err != nil {
		t.Fatalf("loadCertificateByFingerprint: %v", err)
	}
	if tlsCert.PrivateKey == nil || len(tlsCert.Certificate) == 0 {
		t.Errorf("loaded TLS cert incomplete")
	}
}

func TestGeminiMetaMime(t *testing.T) {
	cases := []struct {
		line string
		want string
		ok   bool
	}{
		{"text/gemini; charset=utf-8", "text/gemini", true},
		{"text/gemini", "text/gemini", true},
		{"text/plain", "text/plain", true},
		{"TEXT/MARKDOWN; charset=utf-8", "text/markdown", true},
		{"# A heading", "", false},
		{"=> /a link", "", false},
		{"just some text line", "", false},
		{"image/png", "image/png", true},
	}
	for _, c := range cases {
		got, ok := geminiMetaMime(c.line)
		if got != c.want || ok != c.ok {
			t.Errorf("geminiMetaMime(%q) = %q,%v want %q,%v", c.line, got, ok, c.want, c.ok)
		}
	}
}

func TestAfterFirstLine(t *testing.T) {
	if got := string(afterFirstLine([]byte("text/gemini\r\n# Hi\n"))); got != "# Hi\n" {
		t.Errorf("afterFirstLine = %q", got)
	}
	if got := afterFirstLine([]byte("text/gemini\r\n")); got != nil {
		t.Errorf("empty body = %q", got)
	}
}

func TestKnownHostsListAndRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts.json")
	kh := NewKnownHosts(path)
	if err := kh.Check("a.example", "fp1"); err != nil {
		t.Fatal(err)
	}
	if err := kh.Check("b.example", "fp2"); err != nil {
		t.Fatal(err)
	}
	list := kh.List()
	if len(list) != 2 || list["a.example"] != "fp1" {
		t.Errorf("list = %v", list)
	}
	if err := kh.Remove("a.example"); err != nil {
		t.Fatal(err)
	}
	if list := kh.List(); len(list) != 1 || list["b.example"] != "fp2" {
		t.Errorf("after remove = %v", list)
	}
}

func TestFetchGopherPlainTextFlag(t *testing.T) {
	host, port, _ := startGopherServer(t, "line one\r\nline two\r\n")
	replier, readMessage := socketPairReplier(t)
	b := &GeminiBackend{bypassedURLs: map[string]bool{}}
	b.fetchGopherPage(replier, "gopher://"+net.JoinHostPort(host, port)+"/0/file.txt", 0)
	_, content := readMessage()
	var resp GeminiResponse
	if err := json.Unmarshal([]byte(content), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.PlainText {
		t.Errorf("gopher text file should be PlainText: %+v", resp)
	}
}
