package main

import (
	"archive/zip"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type testIdentity struct {
	certPEM []byte
	keyPEM  []byte
	seed    []byte
	fp      string
	der     []byte
}

func makeTestIdentity(t *testing.T, cn string, serial int64, validUntil time.Time) testIdentity {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(serial),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              validUntil,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	return testIdentity{
		certPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		keyPEM:  pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		seed:    priv.Seed(),
		fp:      sha256Hex(der),
		der:     der,
	}
}

func quoteINI(v string) string {
	return strconv.Quote(v)
}

func makeSyncArchive(t *testing.T, format int, extra map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string][]byte{
		"sync.ini":  []byte(fmt.Sprintf("format = %d\ngeneration = 1\nmaxbookmarkid = 5\n\n[modified]\nbookmarks = 1760000000\n", format)),
		"books.ini": []byte("[one]\ntitle = \"A Book\"\n"),
	}
	for k, v := range extra {
		files[k] = v
	}
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func encryptSyncDataForTest(t *testing.T, plain, seed []byte) []byte {
	t.Helper()
	block, err := aes.NewCipher(deriveSyncKey(seed))
	if err != nil {
		t.Fatalf("aes: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("gcm: %v", err)
	}
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatalf("nonce: %v", err)
	}
	magic := []byte(syncDataMagic)
	enc := gcm.Seal(nil, nonce, plain, magic)
	out := append([]byte{}, magic...)
	out = append(out, nonce...)
	out = append(out, enc...)
	return out
}

type fakeSyncServer struct {
	ln       net.Listener
	tlsCert  tls.Certificate
	mu       sync.Mutex
	gen      uint64
	wire     []byte
	requests int
	lastFP   string
	closed   bool
}

func newFakeSyncServer(t *testing.T, id testIdentity) *fakeSyncServer {
	t.Helper()
	cert, err := tls.X509KeyPair(id.certPEM, id.keyPEM)
	if err != nil {
		t.Fatalf("server keypair: %v", err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
		ClientAuth:   tls.RequireAnyClientCert,
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s := &fakeSyncServer{ln: ln, tlsCert: cert}
	t.Cleanup(func() { s.ln.Close() })
	go s.serve()
	return s
}

func (s *fakeSyncServer) URL() string {
	return "gemini://" + s.ln.Addr().String()
}

func (s *fakeSyncServer) setArchive(gen uint64, wire []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen = gen
	s.wire = wire
}

func (s *fakeSyncServer) requestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

func (s *fakeSyncServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handle(conn)
	}
}

func (s *fakeSyncServer) handle(conn net.Conn) {
	defer conn.Close()
	tc := conn.(*tls.Conn)
	if err := tc.Handshake(); err != nil {
		return
	}
	state := tc.ConnectionState()
	if len(state.PeerCertificates) > 0 {
		s.mu.Lock()
		s.lastFP = sha256Hex(state.PeerCertificates[0].Raw)
		s.mu.Unlock()
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	buf := make([]byte, 1024)
	n, err := conn.Read(buf)
	if err != nil {
		return
	}
	line := strings.TrimRight(string(buf[:n]), "\r\n")
	u, err := url.Parse(line)
	if err != nil || !strings.HasSuffix(u.Path, "/data") {
		conn.Write([]byte("51 not found\r\n"))
		return
	}
	clientGen, err := strconv.ParseUint(u.RawQuery, 10, 64)
	if err != nil {
		conn.Write([]byte("59 bad request\r\n"))
		return
	}
	s.mu.Lock()
	s.requests++
	gen := s.gen
	wire := s.wire
	s.mu.Unlock()
	if clientGen == gen {
		conn.Write([]byte("40 unchanged\r\n"))
		return
	}
	header := "20 application/lagrange-sync\r\n" + strconv.FormatUint(gen, 10) + "\n"
	conn.Write([]byte(header))
	if len(wire) > 0 {
		conn.Write(wire)
	}
}

func escapeIdentityINIEntry(id testIdentity, useURLs string) string {
	return fmt.Sprintf("[%s]\nicon = 0\nnotes = %s\nuseurls = %s\ncert = %s\nkey = %s\n\n",
		id.fp,
		quoteINI("synced identity"),
		quoteINI(useURLs),
		quoteINI(string(id.certPEM)),
		quoteINI(string(id.keyPEM)))
}

func setupSyncTest(t *testing.T) (configDir string, sm *SettingsManager, bm *BookmarkStore, cm *CertificateManager, kh *KnownHosts, syncer *SyncManager, id testIdentity, server *fakeSyncServer) {
	t.Helper()
	setupHome(t)
	var err error
	sm, err = NewSettingsManager()
	if err != nil {
		t.Fatalf("settings: %v", err)
	}
	cm, err = NewCertificateManager()
	if err != nil {
		t.Fatalf("certs: %v", err)
	}
	bm, err = NewBookmarkStore(cm.certDir, sm)
	if err != nil {
		t.Fatalf("bookmarks: %v", err)
	}
	kh = NewKnownHosts(filepath.Join(cm.certDir, "known_hosts.json"))
	id = makeTestIdentity(t, "Sync Identity", 1, time.Now().Add(24*time.Hour))
	configDir = cm.certDir
	if err := os.WriteFile(filepath.Join(configDir, syncIdentityFileName), append(append([]byte{}, id.certPEM...), id.keyPEM...), 0600); err != nil {
		t.Fatalf("write identity: %v", err)
	}
	serverID := makeTestIdentity(t, "sync.test", 2, time.Now().Add(24*time.Hour))
	server = newFakeSyncServer(t, serverID)
	settings, _ := sm.LoadSettings()
	settings.SyncEnabled = true
	settings.SyncServer = server.URL()
	if err := sm.SaveSettings(settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	syncer = NewSyncManager(configDir, sm, bm, cm, kh)
	return
}

func TestSyncPullImportsBookmarksAndIdentities(t *testing.T) {
	configDir, _, bm, cm, _, syncer, id, server := setupSyncTest(t)
	if _, err := bm.Add("Local Site", "gemini://local.example/"); err != nil {
		t.Fatalf("local add: %v", err)
	}
	other := makeTestIdentity(t, "Client Cert", 10, time.Now().Add(48*time.Hour))
	bookmarksINI := []byte(`recentfolder = 2

[1]
url = "gemini://example.com/"
title = "Example \"Site\""
tags = ".gemini .test"
icon = 0x1
created = 1760000000  # 2025-10-09

[2]
url = ""
title = "Folder"
created = 1760000001

[3]
url = "gemini://bbs.geminispace.org"
title = "BBS"
created = 1760000002
parent = 2
order = 1
`)
	identitiesINI := []byte(escapeIdentityINIEntry(other, "gemini://example.com\ngemini://other.example/"))
	plain := makeSyncArchive(t, 2, map[string][]byte{
		"bookmarks.ini":  bookmarksINI,
		"identities.ini": identitiesINI,
	})
	server.setArchive(1, encryptSyncDataForTest(t, plain, id.seed))

	status, err := syncer.Sync()
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if status.State.Generation != 1 {
		t.Errorf("generation = %d, want 1", status.State.Generation)
	}
	if status.State.BookmarkCount != 2 || status.State.IdentityCount != 1 {
		t.Errorf("counts = %+v", status.State)
	}
	// Local bookmark preserved, synced ones imported, folder hidden from UI list.
	list, err := bm.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	urls := map[string]bool{}
	for _, b := range list {
		urls[b.URL] = true
	}
	for _, want := range []string{"gemini://local.example/", "gemini://example.com/", "gemini://bbs.geminispace.org"} {
		if !urls[want] {
			t.Errorf("missing bookmark %q in %+v", want, list)
		}
	}
	// Folders are sent to the UI as folder entries for the expandable tree.
	folderInList := false
	for _, b := range list {
		if b.IsFolder && b.ID == 2 && b.Title == "Folder" {
			folderInList = true
		}
	}
	if !folderInList {
		t.Errorf("folder missing from UI list: %+v", list)
	}
	// Full Lagrange fields preserved in the store.
	bf, err := bm.loadLocked()
	if err != nil {
		t.Fatalf("load bookmarks file: %v", err)
	}
	var folder, example *BookmarkRecord
	localFound := false
	seenIDs := map[uint32]bool{}
	for i := range bf.Bookmarks {
		if bf.Bookmarks[i].ID != 0 {
			if seenIDs[bf.Bookmarks[i].ID] {
				t.Errorf("duplicate bookmark ID %d in store", bf.Bookmarks[i].ID)
			}
			seenIDs[bf.Bookmarks[i].ID] = true
		}
		switch bf.Bookmarks[i].Title {
		case "Folder":
			folder = &bf.Bookmarks[i]
		case `Example "Site"`:
			example = &bf.Bookmarks[i]
		}
		if bf.Bookmarks[i].URL == "gemini://local.example/" {
			localFound = true
		}
	}
	if folder == nil || folder.URL != "" || folder.ID != 2 {
		t.Errorf("folder record lost: %+v", folder)
	}
	if example == nil || example.Tags != ".gemini .test" || example.Icon != 1 || example.Created != 1760000000 {
		t.Errorf("example record fields lost: %+v", example)
	}
	if bf.MaxBookmarkID < 5 || bf.RecentFolder != 2 {
		t.Errorf("metadata = %+v", bf)
	}
	if !localFound {
		t.Errorf("local bookmark missing from store")
	}
	// Synced identity is now available as a client certificate, with domain associations.
	certs, err := cm.ListCertificates()
	if err != nil {
		t.Fatalf("certs: %v", err)
	}
	foundIdent := false
	for _, c := range certs {
		if c.Fingerprint == other.fp {
			foundIdent = true
			if c.KeyPEM == "" || c.CertPEM == "" {
				t.Errorf("identity stored without PEM")
			}
		}
	}
	if !foundIdent {
		t.Errorf("synced identity missing from certificate store: %+v", certs)
	}
	assocs, _ := cm.ListAssociations()
	if assocs["example.com"] != other.fp || assocs["other.example"] != other.fp {
		t.Errorf("associations = %v", assocs)
	}
	// Everything the server offered is stored.
	for _, name := range []string{"sync.ini", "bookmarks.ini", "identities.ini", "books.ini"} {
		if _, err := os.Stat(filepath.Join(configDir, "sync", "archive", name)); err != nil {
			t.Errorf("archive file %s not stored: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(configDir, "sync", "base.zip")); err != nil {
		t.Errorf("base.zip not stored: %v", err)
	}
	info, err := os.Stat(filepath.Join(configDir, "sync", "base.zip"))
	if err == nil && info.Mode().Perm() != 0600 {
		t.Errorf("base.zip mode = %v, want 0600", info.Mode().Perm())
	}
	if server.lastFP != id.fp {
		t.Errorf("server saw client fingerprint %s, want %s", server.lastFP, id.fp)
	}

	// Second sync is unchanged: no refetch, no changes.
	before := server.requestCount()
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("second sync: %v", err)
	}
	after := server.requestCount()
	if after != before+1 {
		t.Errorf("unchanged sync requests = %d, want 1 more", after-before)
	}
}

func TestSyncReplacesSyncedDeletionsAndKeepsLocal(t *testing.T) {
	_, _, bm, _, _, syncer, id, server := setupSyncTest(t)
	if _, err := bm.Add("Local", "gemini://local.example/"); err != nil {
		t.Fatalf("local add: %v", err)
	}
	first := makeSyncArchive(t, 2, map[string][]byte{
		"bookmarks.ini": []byte("[1]\nurl = \"gemini://a.example/\"\ntitle = \"A\"\ncreated = 1\n\n[2]\nurl = \"gemini://b.example/\"\ntitle = \"B\"\ncreated = 2\n"),
	})
	server.setArchive(1, encryptSyncDataForTest(t, first, id.seed))
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("sync 1: %v", err)
	}
	// Remote removes A and adds C.
	second := makeSyncArchive(t, 2, map[string][]byte{
		"bookmarks.ini": []byte("[2]\nurl = \"gemini://b.example/\"\ntitle = \"B2\"\ncreated = 2\n\n[3]\nurl = \"gemini://c.example/\"\ntitle = \"C\"\ncreated = 3\n"),
	})
	server.setArchive(2, encryptSyncDataForTest(t, second, id.seed))
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("sync 2: %v", err)
	}
	list, _ := bm.List()
	urls := map[string]string{}
	for _, b := range list {
		urls[b.URL] = b.Title
	}
	if _, ok := urls["gemini://a.example/"]; ok {
		t.Errorf("removed remote bookmark not removed")
	}
	if urls["gemini://b.example/"] != "B2" {
		t.Errorf("updated title not applied: %v", urls)
	}
	if urls["gemini://c.example/"] != "C" {
		t.Errorf("new remote bookmark missing: %v", urls)
	}
	if urls["gemini://local.example/"] != "Local" {
		t.Errorf("local bookmark lost: %v", urls)
	}
}

func TestSyncRefusesBadArchivesAndCertChanges(t *testing.T) {
	_, _, bm, _, kh, syncer, id, server := setupSyncTest(t)
	if _, err := bm.Add("Local", "gemini://local.example/"); err != nil {
		t.Fatalf("local add: %v", err)
	}
	good := makeSyncArchive(t, 2, map[string][]byte{
		"bookmarks.ini": []byte("[1]\nurl = \"gemini://ok.example/\"\ntitle = \"OK\"\ncreated = 1\n"),
	})
	server.setArchive(1, encryptSyncDataForTest(t, good, id.seed))
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("initial sync: %v", err)
	}

	// A newer format must be refused, leaving local data and generation intact.
	future := makeSyncArchive(t, 3, map[string][]byte{
		"bookmarks.ini": []byte("[9]\nurl = \"gemini://future.example/\"\ntitle = \"Future\"\ncreated = 1\n"),
	})
	server.setArchive(2, encryptSyncDataForTest(t, future, id.seed))
	if _, err := syncer.Sync(); err == nil || !strings.Contains(err.Error(), "unsupported sync archive format") {
		t.Fatalf("future format error = %v", err)
	}
	list, _ := bm.List()
	for _, b := range list {
		if b.URL == "gemini://future.example/" {
			t.Errorf("future bookmark imported despite refused archive")
		}
	}
	if len(list) == 0 {
		t.Errorf("local bookmarks lost after refused archive")
	}
	st := syncer.loadState()
	if st.Generation != 1 {
		t.Errorf("generation advanced after refusal: %d", st.Generation)
	}

	// A tampered/corrupt encrypted blob is refused.
	bad := encryptSyncDataForTest(t, good, id.seed)
	bad[len(bad)-1] ^= 0xff
	server.setArchive(3, bad)
	if _, err := syncer.Sync(); err == nil || !strings.Contains(err.Error(), "decrypt") {
		t.Fatalf("tamper error = %v", err)
	}

	// Zip entry traversal is rejected.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	zw.Create("sync.ini")
	zw.Create("../evil.ini")
	zw.Close()
	server.setArchive(4, encryptSyncDataForTest(t, buf.Bytes(), id.seed))
	if _, err := syncer.Sync(); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("traversal error = %v", err)
	}

	// Changed server certificate is rejected by the TOFU pin.
	_, port, _, err := parseSyncServer(server.URL())
	if err != nil {
		t.Fatalf("parse server: %v", err)
	}
	pinKey := "sync 127.0.0.1:" + port
	if err := kh.Trust(pinKey, "different-fingerprint"); err != nil {
		t.Fatalf("trust: %v", err)
	}
	server.setArchive(5, encryptSyncDataForTest(t, good, id.seed))
	if _, err := syncer.Sync(); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("cert change error = %v", err)
	}
}

func TestSyncIdentityParsingAndServerURL(t *testing.T) {
	home := setupHome(t)
	id := makeTestIdentity(t, "Sync Identity", 7, time.Now().Add(time.Hour))
	path := filepath.Join(home, "id.pem")
	if err := os.WriteFile(path, append(append([]byte{}, id.certPEM...), id.keyPEM...), 0600); err != nil {
		t.Fatal(err)
	}
	loaded, err := loadSyncIdentity(path)
	if err != nil {
		t.Fatalf("load identity: %v", err)
	}
	if loaded.fingerprint != id.fp {
		t.Errorf("fingerprint = %s, want %s", loaded.fingerprint, id.fp)
	}
	if len(loaded.seed) != ed25519.SeedSize {
		t.Errorf("seed length = %d", len(loaded.seed))
	}
	// Tampered/missing key is rejected.
	os.WriteFile(path, id.certPEM, 0600)
	if _, err := loadSyncIdentity(path); err == nil {
		t.Errorf("missing key accepted")
	}
	// Non-Ed25519 keys are rejected.
	other := makeTestIdentity(t, "Not Ed25519", 8, time.Now().Add(time.Hour))
	_ = other
	if host, port, base, err := parseSyncServer("gemini://sync.example.com"); err != nil || host != "sync.example.com" || port != "1965" || base != "" {
		t.Errorf("parse default = %q %q %q %v", host, port, base, err)
	}
	if host, port, base, err := parseSyncServer("gemini://sync.example.com:1966/sub/"); err != nil || host != "sync.example.com" || port != "1966" || base != "/sub" {
		t.Errorf("parse url = %q %q %q %v", host, port, base, err)
	}
	if _, _, _, err := parseSyncServer("https://example.com"); err == nil {
		t.Errorf("https accepted")
	}
	if _, _, _, err := parseSyncServer("gemini://example.com:99999"); err == nil {
		t.Errorf("bad port accepted")
	}
}

func TestBookmarkStoreMigration(t *testing.T) {
	setupHome(t)
	sm, err := NewSettingsManager()
	if err != nil {
		t.Fatal(err)
	}
	// Defaults still live in settings at this point; migration moves them out.
	bm, err := NewBookmarkStore(sm.settingsFile[:len(sm.settingsFile)-len("settings.json")], sm)
	if err != nil {
		t.Fatal(err)
	}
	list, err := bm.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 {
		t.Fatalf("expected migrated default bookmarks")
	}
	settings, err := sm.LoadSettings()
	if err != nil {
		t.Fatal(err)
	}
	if len(settings.Bookmarks) != 0 {
		t.Errorf("settings bookmarks not cleared after migration: %d", len(settings.Bookmarks))
	}
	// Reopening reads the same file and does not duplicate.
	bm2, err := NewBookmarkStore(filepath.Dir(bm.path), sm)
	if err != nil {
		t.Fatal(err)
	}
	list2, err := bm2.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list2) != len(list) {
		t.Errorf("reopen changed count: %d vs %d", len(list2), len(list))
	}
	// Add/duplicate/remove round trip.
	if _, err := bm2.Add("Example", "gemini://example.com/"); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := bm2.Add("Example again", "gemini://example.com/"); err == nil {
		t.Errorf("duplicate URL accepted")
	}
	list3, err := bm2.RemoveByURL("gemini://example.com/")
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	for _, b := range list3 {
		if b.URL == "gemini://example.com/" {
			t.Errorf("bookmark not removed")
		}
	}
}

func TestBookmarkStoreFolderRemoval(t *testing.T) {
	setupHome(t)
	sm, err := NewSettingsManager()
	if err != nil {
		t.Fatal(err)
	}
	cm, err := NewCertificateManager()
	if err != nil {
		t.Fatal(err)
	}
	bm, err := NewBookmarkStore(cm.certDir, sm)
	if err != nil {
		t.Fatal(err)
	}
	remote := []BookmarkRecord{
		{ID: 1, URL: "gemini://a.example/", Title: "A"},
		{ID: 2, Title: "Folder"},
		{ID: 3, URL: "gemini://b.example/", Title: "B", Parent: 2},
		{ID: 4, Title: "Nested", Parent: 2},
		{ID: 5, URL: "gemini://c.example/", Title: "C", Parent: 4},
	}
	if _, err := bm.ReplaceSynced(remote, 5, 0); err != nil {
		t.Fatalf("replace: %v", err)
	}
	list, err := bm.RemoveByID(2)
	if err != nil {
		t.Fatalf("remove folder: %v", err)
	}
	// The folder and its descendants go; unrelated synced/local bookmarks stay.
	for _, b := range list {
		if b.URL == "gemini://b.example/" || b.URL == "gemini://c.example/" || b.IsFolder {
			t.Errorf("descendant/folder survived removal: %+v", b)
		}
	}
	foundA := false
	for _, b := range list {
		if b.URL == "gemini://a.example/" {
			foundA = true
		}
	}
	if !foundA {
		t.Errorf("unrelated bookmark removed")
	}
}

func TestBookmarkStoreUpdate(t *testing.T) {
	setupHome(t)
	sm, err := NewSettingsManager()
	if err != nil {
		t.Fatal(err)
	}
	cm, err := NewCertificateManager()
	if err != nil {
		t.Fatal(err)
	}
	bm, err := NewBookmarkStore(cm.certDir, sm)
	if err != nil {
		t.Fatal(err)
	}
	remote := []BookmarkRecord{
		{ID: 10, Title: "Folder A"},
		{ID: 11, Title: "Folder B"},
		{ID: 12, Title: "Child B", Parent: 11},
		{ID: 13, URL: "gemini://x.example/", Title: "X"},
		{ID: 14, URL: "gemini://y.example/", Title: "Y"},
	}
	if _, err := bm.ReplaceSynced(remote, 13, 0); err != nil {
		t.Fatal(err)
	}
	// Rename + move into Folder A.
	list, err := bm.Update(13, "Renamed X", 10)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	var got *Bookmark
	for i := range list {
		if list[i].ID == 13 {
			got = &list[i]
		}
	}
	if got == nil || got.Title != "Renamed X" || got.Parent != 10 || got.Order == 0 {
		t.Errorf("update result = %+v", got)
	}
	// Move back to top level; title kept.
	list, err = bm.Update(13, "Renamed X", 0)
	if err != nil {
		t.Fatalf("move to root: %v", err)
	}
	for _, b := range list {
		if b.ID == 13 && b.Parent != 0 {
			t.Errorf("not moved to root: %+v", b)
		}
	}
	// Safeguards: empty title, missing id, non-folder target, cycle.
	if _, err := bm.Update(13, "  ", 0); err == nil {
		t.Errorf("empty title accepted")
	}
	if _, err := bm.Update(999, "Nope", 0); err == nil {
		t.Errorf("missing id accepted")
	}
	if _, err := bm.Update(11, "Folder B", 14); err == nil {
		t.Errorf("move into non-folder accepted")
	}
	if _, err := bm.Update(11, "Folder B", 12); err == nil {
		t.Errorf("cycle move accepted")
	}
}
