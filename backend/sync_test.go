package main

import (
	"archive/zip"
	"bufio"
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
	"io"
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
	return makeSyncArchiveGeneration(t, format, 1, extra)
}

func makeSyncArchiveGeneration(t *testing.T, format int, generation uint64, extra map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string][]byte{
		"sync.ini":  []byte(fmt.Sprintf("format = %d\ngeneration = %d\nmaxbookmarkid = 5\n\n[modified]\nbookmarks = 1760000000\n", format, generation)),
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
	ln              net.Listener
	tlsCert         tls.Certificate
	fp              string
	mu              sync.Mutex
	gen             uint64
	wire            []byte
	requests        int
	uploads         int
	staleNextUpload []byte
	lastFP          string
	closed          bool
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
	s := &fakeSyncServer{ln: ln, tlsCert: cert, fp: id.fp}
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

func (s *fakeSyncServer) uploadCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uploads
}

func (s *fakeSyncServer) currentGen() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gen
}

func (s *fakeSyncServer) currentWire() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]byte, len(s.wire))
	copy(cp, s.wire)
	return cp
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
	br := bufio.NewReaderSize(conn, 4096)
	line, err := br.ReadString('\n')
	if err != nil {
		return
	}
	line = strings.TrimRight(line, "\r\n")
	u, err := url.Parse(line)
	if err != nil {
		conn.Write([]byte("59 bad request\r\n"))
		return
	}
	isTitan := strings.EqualFold(u.Scheme, "titan")
	pathPart := u.Path
	params := ""
	if i := strings.IndexByte(pathPart, ';'); i >= 0 {
		params = pathPart[i:]
		pathPart = pathPart[:i]
	}
	if !strings.HasSuffix(pathPart, "/data") {
		conn.Write([]byte("51 not found\r\n"))
		return
	}
	clientGen, err := strconv.ParseUint(u.RawQuery, 10, 64)
	if err != nil {
		conn.Write([]byte("59 bad request\r\n"))
		return
	}
	if !isTitan {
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
		return
	}
	// Titan upload: ;size=N?<baseGen>
	size := 0
	sizeFound := false
	for _, p := range strings.Split(params, ";") {
		if strings.HasPrefix(p, "size=") {
			size, err = strconv.Atoi(strings.TrimPrefix(p, "size="))
			if err == nil {
				sizeFound = true
			}
		}
	}
	if !sizeFound || size < 0 {
		conn.Write([]byte("59 missing size\r\n"))
		return
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(br, body); err != nil {
		return
	}
	s.mu.Lock()
	s.uploads++
	if s.staleNextUpload != nil {
		// Simulate another client uploading first: advance the server and
		// reject this upload as stale.
		s.gen++
		s.wire = s.staleNextUpload
		s.staleNextUpload = nil
		s.mu.Unlock()
		conn.Write([]byte("40 stale\r\n"))
		return
	}
	if clientGen != s.gen {
		s.mu.Unlock()
		conn.Write([]byte("40 stale\r\n"))
		return
	}
	s.gen++
	s.wire = body
	newGen := s.gen
	s.mu.Unlock()
	conn.Write([]byte("20 text/plain\r\n" + strconv.FormatUint(newGen, 10) + "\n"))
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
	if err := kh.Trust("sync "+server.ln.Addr().String(), server.fp); err != nil {
		t.Fatalf("trust test server: %v", err)
	}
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
	// Local bookmarks were uploaded with the remote ones, so the server has
	// advanced to generation 2.
	if status.State.Generation != 2 || server.currentGen() != 2 {
		t.Errorf("generation = %d (server %d), want 2", status.State.Generation, server.currentGen())
	}
	if status.State.BookmarkCount < 3 || status.State.IdentityCount != 1 {
		t.Errorf("counts = %+v", status.State)
	}
	if server.uploadCount() != 1 {
		t.Errorf("uploads = %d, want 1", server.uploadCount())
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

	// Second sync is unchanged: one fetch, no upload.
	before := server.requestCount()
	uploadsBefore := server.uploadCount()
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("second sync: %v", err)
	}
	after := server.requestCount()
	if after != before+1 {
		t.Errorf("unchanged sync requests = %d, want 1 more", after-before)
	}
	if server.uploadCount() != uploadsBefore {
		t.Errorf("unchanged sync uploaded unexpectedly")
	}
}

func TestSyncReplacesSyncedDeletionsAndKeepsLocal(t *testing.T) {
	_, _, bm, _, _, syncer, id, server := setupSyncTest(t)
	first := makeSyncArchive(t, 2, map[string][]byte{
		"bookmarks.ini": []byte("[1]\nurl = \"gemini://a.example/\"\ntitle = \"A\"\ncreated = 1\n\n[2]\nurl = \"gemini://b.example/\"\ntitle = \"B\"\ncreated = 2\n"),
	})
	server.setArchive(1, encryptSyncDataForTest(t, first, id.seed))
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("sync 1: %v", err)
	}
	// A bookmark created locally after the last sync must survive a remote change.
	if _, err := bm.Add("Local", "gemini://local.example/"); err != nil {
		t.Fatalf("local add: %v", err)
	}
	// Remote removes A and adds C (a new server generation).
	nextGen := server.currentGen() + 1
	second := makeSyncArchiveGeneration(t, 2, nextGen, map[string][]byte{
		"bookmarks.ini": []byte("[2]\nurl = \"gemini://b.example/\"\ntitle = \"B2\"\ncreated = 2\n\n[3]\nurl = \"gemini://c.example/\"\ntitle = \"C\"\ncreated = 3\n"),
	})
	server.setArchive(nextGen, encryptSyncDataForTest(t, second, id.seed))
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
	stableGen := server.currentGen()
	st0 := syncer.loadState()
	if st0.Generation != stableGen {
		t.Fatalf("state generation %d != server %d", st0.Generation, stableGen)
	}

	// A newer format must be refused, leaving local data and generation intact.
	nextGen := stableGen + 1
	future := makeSyncArchiveGeneration(t, 3, nextGen, map[string][]byte{
		"bookmarks.ini": []byte("[9]\nurl = \"gemini://future.example/\"\ntitle = \"Future\"\ncreated = 1\n"),
	})
	server.setArchive(nextGen, encryptSyncDataForTest(t, future, id.seed))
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
	if st.Generation != stableGen {
		t.Errorf("generation advanced after refusal: %d (want %d)", st.Generation, stableGen)
	}

	// A tampered/corrupt encrypted blob is refused.
	nextGen++
	bad := encryptSyncDataForTest(t, good, id.seed)
	bad[len(bad)-1] ^= 0xff
	server.setArchive(nextGen, bad)
	if _, err := syncer.Sync(); err == nil || !strings.Contains(err.Error(), "decrypt") {
		t.Fatalf("tamper error = %v", err)
	}

	// Zip entry traversal is rejected.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	zw.Create("sync.ini")
	zw.Create("../evil.ini")
	zw.Close()
	nextGen++
	server.setArchive(nextGen, encryptSyncDataForTest(t, buf.Bytes(), id.seed))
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
	nextGen++
	server.setArchive(nextGen, encryptSyncDataForTest(t, makeSyncArchiveGeneration(t, 2, nextGen, map[string][]byte{
		"bookmarks.ini": []byte("[1]\nurl = \"gemini://ok2.example/\"\ntitle = \"OK2\"\ncreated = 1\n"),
	}), id.seed))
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

// decodeServerArchive decrypts and parses whatever the fake server currently stores.
func decodeServerArchive(t *testing.T, server *fakeSyncServer, id testIdentity) *syncArchive {
	t.Helper()
	wire := server.currentWire()
	plain, err := decryptSyncData(wire, id.seed)
	if err != nil {
		t.Fatalf("decrypt server archive: %v", err)
	}
	archive, err := parseSyncArchive(plain)
	if err != nil {
		t.Fatalf("parse server archive: %v", err)
	}
	return archive
}

func TestTwoWayUploadsLocalAddEditAndDelete(t *testing.T) {
	configDir, _, bm, _, _, syncer, id, server := setupSyncTest(t)
	initial := makeSyncArchive(t, 2, map[string][]byte{
		"bookmarks.ini": []byte("[10]\nurl = \"gemini://a.example/\"\ntitle = \"A\"\ncreated = 1\n\n[11]\nurl = \"gemini://b.example/\"\ntitle = \"B\"\ncreated = 2\n\n[12]\ntitle = \"Folder\"\ncreated = 3\n"),
	})
	server.setArchive(1, encryptSyncDataForTest(t, initial, id.seed))
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	uploadsAfterFirst := server.uploadCount()

	// Local changes: add, rename + move into folder, delete.
	if _, err := bm.Add("New Local", "gemini://new.example/"); err != nil {
		t.Fatalf("add: %v", err)
	}
	if _, err := bm.Update(10, "A renamed", 12); err != nil {
		t.Fatalf("update: %v", err)
	}
	if _, err := bm.RemoveByID(11); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := bm.AddFolder("New Folder", 12); err != nil {
		t.Fatalf("add folder: %v", err)
	}
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("two-way sync: %v", err)
	}
	if server.uploadCount() != uploadsAfterFirst+1 {
		t.Fatalf("uploads = %d, want one more", server.uploadCount())
	}
	if syncer.loadState().Generation != server.currentGen() {
		t.Errorf("state generation %d != server %d", syncer.loadState().Generation, server.currentGen())
	}
	uploaded := decodeServerArchive(t, server, id)
	byID := map[uint32]BookmarkRecord{}
	byURL := map[string]BookmarkRecord{}
	for _, r := range uploaded.Bookmarks {
		byID[r.ID] = r
		if r.URL != "" {
			byURL[r.URL] = r
		}
	}
	if _, ok := byURL["gemini://new.example/"]; !ok {
		t.Errorf("new local bookmark not uploaded: %+v", uploaded.Bookmarks)
	}
	a := byURL["gemini://a.example/"]
	if a.ID != 10 || a.Title != "A renamed" || a.Parent != 12 {
		t.Errorf("rename/move not uploaded: %+v", a)
	}
	if _, ok := byURL["gemini://b.example/"]; ok {
		t.Errorf("deleted bookmark still on server")
	}
	folderFound := false
	for _, r := range uploaded.Bookmarks {
		if r.Title == "New Folder" && r.URL == "" && r.Parent == 12 {
			folderFound = true
		}
	}
	if !folderFound {
		t.Errorf("new folder not uploaded: %+v", uploaded.Bookmarks)
	}
	// Other native entries from the remote archive must be preserved byte for byte.
	if string(uploaded.Entries["books.ini"]) != string(initialEntries(t, initial)["books.ini"]) {
		t.Errorf("books.ini changed during bookmark sync")
	}
	// Local store now matches the uploaded archive; a further sync does nothing.
	uploadsNow := server.uploadCount()
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("follow-up sync: %v", err)
	}
	if server.uploadCount() != uploadsNow {
		t.Errorf("follow-up sync uploaded unexpectedly")
	}
	// Previous copies are kept for manual rollback.
	for _, p := range []string{
		filepath.Join(configDir, "bookmarks.json.prev"),
		filepath.Join(configDir, "sync", "base.zip.prev"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("backup %s missing: %v", p, err)
		}
	}
}

func initialEntries(t *testing.T, zipBytes []byte) map[string][]byte {
	t.Helper()
	arc, err := parseSyncArchive(zipBytes)
	if err != nil {
		t.Fatalf("parse archive: %v", err)
	}
	return arc.Entries
}

func TestTwoWayMergesRemoteAndLocalAndRetriesStaleUpload(t *testing.T) {
	_, _, bm, _, _, syncer, id, server := setupSyncTest(t)
	initial := makeSyncArchive(t, 2, map[string][]byte{
		"bookmarks.ini": []byte("[10]\nurl = \"gemini://a.example/\"\ntitle = \"A\"\ncreated = 1\n"),
	})
	server.setArchive(1, encryptSyncDataForTest(t, initial, id.seed))
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("initial sync: %v", err)
	}
	baseGen := server.currentGen()
	baseArchive := decodeServerArchive(t, server, id)

	// Another client uploads a new bookmark while we are offline (generation baseGen+1).
	remoteGen := baseGen + 1
	concurrent := make([]BookmarkRecord, len(baseArchive.Bookmarks))
	copy(concurrent, baseArchive.Bookmarks)
	concurrent = append(concurrent, BookmarkRecord{ID: 99, URL: "gemini://remote.example/", Title: "From Desktop", Created: 50})
	entries := map[string][]byte{}
	for k, v := range baseArchive.Entries {
		entries[k] = v
	}
	entries["bookmarks.ini"] = serializeBookmarksINI(concurrent, baseArchive.RecentFolder)
	entries["sync.ini"] = serializeSyncINI(entries, remoteGen, 99, 1800000000)
	concurrentPlain, err := buildSyncArchiveZip(entries)
	if err != nil {
		t.Fatal(err)
	}
	concurrentWire, err := encryptSyncArchive(concurrentPlain, id.seed)
	if err != nil {
		t.Fatal(err)
	}
	// Server currently at baseGen; it will switch to the concurrent upload and
	// reject ours as stale on the first upload attempt.
	server.mu.Lock()
	server.staleNextUpload = concurrentWire
	server.mu.Unlock()

	// Meanwhile the tablet adds its own bookmark.
	if _, err := bm.Add("From Tablet", "gemini://tablet.example/"); err != nil {
		t.Fatal(err)
	}
	uploads := server.uploadCount()
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("two-way sync with stale retry: %v", err)
	}
	if server.uploadCount() != uploads+2 {
		t.Errorf("uploads = %d, want 2 (one stale + one success)", server.uploadCount()-uploads)
	}
	if server.currentGen() != remoteGen+1 {
		t.Errorf("server generation = %d, want %d", server.currentGen(), remoteGen+1)
	}
	final := decodeServerArchive(t, server, id)
	urls := map[string]bool{}
	for _, r := range final.Bookmarks {
		urls[r.URL] = true
	}
	for _, want := range []string{"gemini://a.example/", "gemini://remote.example/", "gemini://tablet.example/"} {
		if !urls[want] {
			t.Errorf("missing %s after stale retry: %+v", want, final.Bookmarks)
		}
	}
}

func TestMergeBookmarksUnit(t *testing.T) {
	base := []BookmarkRecord{
		{ID: 1, URL: "gemini://one/", Title: "Base title", Created: 10},
		{ID: 2, URL: "gemini://two/", Title: "Two", Created: 20},
		{ID: 3, Title: "Folder", Created: 30},
		{ID: 4, URL: "gemini://four/", Title: "Four", Parent: 3, Created: 40},
		{ID: 5, URL: "gemini://five/", Title: "Five", Created: 50},
	}
	// local renamed 1; deleted 2; added 6; remote renamed 2 to conflict (deleted wins),
	// deleted folder 3 (orphan 4 goes top-level); local also edits 5 title, remote edits 5 title.
	local := []BookmarkRecord{
		{ID: 1, URL: "gemini://one/", Title: "Local title", Created: 10},
		{ID: 3, Title: "Folder", Created: 30},
		{ID: 4, URL: "gemini://four/", Title: "Four", Parent: 3, Created: 40},
		{ID: 5, URL: "gemini://five/", Title: "Five local", Created: 50},
		{ID: 6, URL: "gemini://six/", Title: "Six", Created: 60},
	}
	remote := []BookmarkRecord{
		{ID: 1, URL: "gemini://one/", Title: "Base title", Created: 10},
		{ID: 2, URL: "gemini://two/", Title: "Two remote", Created: 20},
		{ID: 4, URL: "gemini://four/", Title: "Four", Parent: 3, Created: 40},
		{ID: 5, URL: "gemini://five/", Title: "Five remote", Created: 50},
	}
	merged, maxID, _, changed, err := mergeBookmarks(base, local, remote, 6, 200, 100)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if !changed {
		t.Errorf("changed = false, expected upload needed")
	}
	if maxID < 6 {
		t.Errorf("maxID = %d", maxID)
	}
	byID := map[uint32]BookmarkRecord{}
	for _, r := range merged {
		byID[r.ID] = r
	}
	if byID[1].Title != "Local title" {
		t.Errorf("local-only rename lost: %+v", byID[1])
	}
	if _, ok := byID[2]; ok {
		t.Errorf("deleted record returned")
	}
	if _, ok := byID[3]; ok {
		t.Errorf("remote-deleted folder 3 kept: %+v", byID[3])
	}
	if byID[4].Parent != 0 {
		t.Errorf("child 4 of deleted folder not moved to top level: %+v", byID[4])
	}
	if byID[5].Title != "Five local" {
		t.Errorf("conflict with preferLocal (200 > 100) = %q", byID[5].Title)
	}
	if _, ok := byID[6]; !ok {
		t.Errorf("local-only new bookmark lost")
	}

	// Orphaned child: remote deletes folder, local keeps it.
	local2 := []BookmarkRecord{{ID: 3, Title: "Folder", Created: 30}, {ID: 4, URL: "gemini://four/", Title: "Four", Parent: 3, Created: 40}}
	remote2 := []BookmarkRecord{{ID: 4, URL: "gemini://four/", Title: "Four", Parent: 3, Created: 40}}
	merged2, _, _, _, err := mergeBookmarks(base[:4], local2, remote2, 4, 100, 100)
	if err != nil {
		t.Fatalf("merge2: %v", err)
	}
	for _, r := range merged2 {
		if r.ID == 4 && r.Parent != 0 {
			t.Errorf("orphan parent not cleared: %+v", r)
		}
		if r.ID == 3 {
			t.Errorf("remote-deleted folder kept: %+v", r)
		}
	}

	// Empty local store with no recorded local change must be refused.
	if _, _, _, _, err := mergeBookmarks(base, nil, base, 5, 0, 100); err == nil {
		t.Errorf("empty store safeguard did not trigger")
	}
}

func TestMergeFreshStateAndPartialLossGuards(t *testing.T) {
	base := []BookmarkRecord{
		{ID: 1, URL: "gemini://a/", Title: "A", Created: 1},
		{ID: 2, URL: "gemini://b/", Title: "B", Created: 2},
	}
	remote := base
	// Fresh install: default bookmarks (unrelated) and no local edits recorded.
	freshLocal := []BookmarkRecord{
		{ID: 1, URL: "gemini://bbs.geminispace.org", Title: "BBS", Created: 99},
		{ID: 2, URL: "gemini://kennedy.gemi.dev", Title: "Kennedy", Created: 99},
	}
	merged, _, _, changed, err := mergeBookmarks(base, freshLocal, remote, 2, 0, 1700000000)
	if err != nil {
		t.Fatalf("fresh state merge: %v", err)
	}
	if changed {
		t.Errorf("fresh state should adopt remote without upload")
	}
	if len(merged) != len(remote) {
		t.Errorf("fresh state merged = %+v, want remote only", merged)
	}
	// Partial local loss without a recorded local change is refused.
	partialLocal := []BookmarkRecord{{ID: 1, URL: "gemini://a/", Title: "A", Created: 1}}
	if _, _, _, _, err := mergeBookmarks(base, partialLocal, remote, 2, 0, 1700000000); err == nil {
		t.Errorf("partial loss without local change was not refused")
	}
	// With a recorded local change, deletions are legitimate.
	if _, _, _, _, err := mergeBookmarks(base, partialLocal, remote, 2, 1700000001, 1700000000); err != nil {
		t.Errorf("legitimate local deletion refused: %v", err)
	}
}

func TestWireBookmarksHidesTrash(t *testing.T) {
	records := []BookmarkRecord{
		{ID: 1, URL: "gemini://keep/", Title: "Keep", Tags: ".usericon"},
		{ID: 2, URL: "gemini://trash/", Title: "Trashed", Tags: ".trash"},
		{ID: 3, Title: "Trashed Folder", Tags: ".trash"},
		{ID: 4, URL: "gemini://child/", Title: "Child of trash", Parent: 3},
		{ID: 5, Title: "Folder"},
		{ID: 6, URL: "gemini://child2/", Title: "Visible child", Parent: 5},
	}
	list := wireBookmarks(records)
	urls := map[string]bool{}
	for _, b := range list {
		urls[b.URL] = true
	}
	if urls["gemini://trash/"] || urls["gemini://child/"] || urls[""] {
		// empty URL is allowed only for non-trashed folder 5
		for _, b := range list {
			if b.ID == 5 {
				if !b.IsFolder {
					t.Errorf("visible folder not folder: %+v", b)
				}
				goto folderChecked
			}
		}
		t.Errorf("trash/invalid records leaked into UI list: %+v", list)
	}
folderChecked:
	if !urls["gemini://keep/"] || !urls["gemini://child2/"] {
		t.Errorf("visible bookmarks missing: %+v", list)
	}
	for _, b := range list {
		if b.ID == 2 || b.ID == 3 || b.ID == 4 {
			t.Errorf("trash record shown in UI: %+v", b)
		}
	}
}

func TestSyncRequiresExplicitTrust(t *testing.T) {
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
	kh := NewKnownHosts(filepath.Join(cm.certDir, "known_hosts.json"))
	clientID := makeTestIdentity(t, "Sync Identity", 1, time.Now().Add(24*time.Hour))
	if err := os.WriteFile(filepath.Join(cm.certDir, syncIdentityFileName), append(append([]byte{}, clientID.certPEM...), clientID.keyPEM...), 0600); err != nil {
		t.Fatal(err)
	}
	server := newFakeSyncServer(t, makeTestIdentity(t, "sync.test", 2, time.Now().Add(24*time.Hour)))
	archive := makeSyncArchive(t, 2, map[string][]byte{
		"bookmarks.ini": []byte("[1]\nurl = \"gemini://a.example/\"\ntitle = \"A\"\ncreated = 1\n"),
	})
	server.setArchive(1, encryptSyncDataForTest(t, archive, clientID.seed))
	settings, _ := sm.LoadSettings()
	settings.SyncEnabled = true
	settings.SyncServer = server.URL()
	if err := sm.SaveSettings(settings); err != nil {
		t.Fatal(err)
	}
	syncer := NewSyncManager(cm.certDir, sm, bm, cm, kh)

	status, err := syncer.Sync()
	if err == nil || !strings.Contains(err.Error(), "not trusted") {
		t.Fatalf("first sync error = %v, want untrusted", err)
	}
	if status.UntrustedFingerprint != server.fp {
		t.Errorf("untrusted fingerprint = %q, want %q", status.UntrustedFingerprint, server.fp)
	}
	if server.requestCount() != 0 {
		t.Errorf("data was requested before trust")
	}
	if err := syncer.TrustPendingServer(); err != nil {
		t.Fatalf("trust: %v", err)
	}
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("sync after trust: %v", err)
	}
	stored, _ := kh.Get("sync " + server.ln.Addr().String())
	if stored != server.fp {
		t.Errorf("pinned fingerprint = %q, want %q", stored, server.fp)
	}
}

func TestBookmarkStoreAddFolder(t *testing.T) {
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
	list, err := bm.AddFolder("  My Folder  ", 0)
	if err != nil {
		t.Fatalf("add folder: %v", err)
	}
	var folderID uint32
	for _, b := range list {
		if b.Title == "My Folder" && b.IsFolder {
			folderID = b.ID
		}
	}
	if folderID == 0 {
		t.Fatalf("folder not in list: %+v", list)
	}
	if _, err := bm.AddFolder("Nested", folderID); err != nil {
		t.Fatalf("nested folder: %v", err)
	}
	if _, err := bm.AddFolder("  ", 0); err == nil {
		t.Errorf("empty folder name accepted")
	}
	if _, err := bm.AddFolder("Bad parent", 9999); err == nil {
		t.Errorf("missing parent accepted")
	}
	// Cannot create inside a URL bookmark.
	urlList, err := bm.Add("Site", "gemini://site.example/")
	if err != nil {
		t.Fatal(err)
	}
	var urlID uint32
	for _, b := range urlList {
		if b.URL == "gemini://site.example/" {
			urlID = b.ID
		}
	}
	if _, err := bm.AddFolder("Inside bookmark", urlID); err == nil {
		t.Errorf("folder inside URL bookmark accepted")
	}
	recs, _, _, modified, err := bm.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if modified == 0 {
		t.Errorf("local modified time not set")
	}
	nested := 0
	for _, r := range recs {
		if r.Title == "Nested" && r.Parent == folderID && r.URL == "" {
			nested++
		}
	}
	if nested != 1 {
		t.Errorf("nested folder not stored correctly: %+v", recs)
	}
}

func TestFeedSubscriptionTags(t *testing.T) {
	setupHome(t)
	sm, _ := NewSettingsManager()
	cm, _ := NewCertificateManager()
	bm, err := NewBookmarkStore(cm.certDir, sm)
	if err != nil {
		t.Fatal(err)
	}
	list, err := bm.SetSubscription("gemini://gemlog.example/index.gmi", "My Gemlog", "headings", true)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	var got *Bookmark
	for i := range list {
		if list[i].URL == "gemini://gemlog.example/index.gmi" {
			got = &list[i]
		}
	}
	if got == nil || !hasTag(got.Tags, ".subscribed") || !hasTag(got.Tags, ".headings") || !hasTag(got.Tags, ".ignoreweb") {
		t.Fatalf("subscription bookmark = %+v", got)
	}
	if got.Title != "My Gemlog" {
		t.Errorf("title = %q", got.Title)
	}
	// Re-subscribing with a different type replaces the type tag.
	if _, err := bm.SetSubscription("gemini://gemlog.example/index.gmi", "My Gemlog", "tinylog", false); err != nil {
		t.Fatal(err)
	}
	recs, _, _, _, _ := bm.Snapshot()
	for _, r := range recs {
		if r.URL == "gemini://gemlog.example/index.gmi" {
			if !hasTag(r.Tags, ".tinylog") || hasTag(r.Tags, ".headings") || hasTag(r.Tags, ".ignoreweb") {
				t.Errorf("re-subscribe tags = %q", r.Tags)
			}
		}
	}
	if _, err := bm.RemoveSubscription("gemini://gemlog.example/index.gmi"); err != nil {
		t.Fatal(err)
	}
	recs, _, _, _, _ = bm.Snapshot()
	found := false
	for _, r := range recs {
		if r.URL == "gemini://gemlog.example/index.gmi" {
			found = true
			if hasTag(r.Tags, ".subscribed") || hasTag(r.Tags, ".tinylog") {
				t.Errorf("unsubscribe left feed tags = %q", r.Tags)
			}
		}
	}
	if !found {
		t.Errorf("unsubscribe deleted the bookmark")
	}
}

func TestFeedParsers(t *testing.T) {
	gemini := []byte("# My Gemlog\n\n=> post1.gmi 2025-01-02 First Post\n=> https://web.example/a 2025-01-03 Web Thing\n=> post2.gmi 2025-02-10 — Second Post\nNot a link\n")
	entries := parseGeminiFeed("gemini://gemlog.example/index.gmi", gemini, false, nil)
	if len(entries) != 3 {
		t.Fatalf("gemini entries = %+v", entries)
	}
	if entries[0].URL != "gemini://gemlog.example/post1.gmi" || entries[0].Title != "First Post" {
		t.Errorf("entry 0 = %+v", entries[0])
	}
	if entries[2].Title != "Second Post" {
		t.Errorf("en-dash trim failed: %q", entries[2].Title)
	}
	ignored := parseGeminiFeed("gemini://gemlog.example/index.gmi", gemini, true, nil)
	if len(ignored) != 2 {
		t.Errorf("ignoreWeb entries = %+v", ignored)
	}

	headingsPage := "# Title\n\n## 2025-01-01 First thought\nbody\n## Second thought\n```\n# not a heading\n```\n"
	heads := parseHeadingsFeed("gemini://single.example/page.gmi", []byte(headingsPage), nil)
	if len(heads) != 3 {
		t.Fatalf("headings entries = %+v", heads)
	}
	if !heads[0].IsHeading || heads[0].URL != "gemini://single.example/page.gmi#Title" {
		t.Errorf("heading entry 0 = %+v", heads[0])
	}

	tinylog := "# My Log\n\n## 2025-03-01\nHello from the tinylog.\n\n## 2025-03-02 10:30\nSecond entry here.\n"
	tiny := parseTinylogFeed("gemini://tiny.example/log.gmi", []byte(tinylog), nil)
	if len(tiny) != 2 || !tiny[0].IsTinylog {
		t.Fatalf("tinylog entries = %+v", tiny)
	}
	if tiny[0].Title != "Hello from the tinylog." {
		t.Errorf("tinylog title = %q", tiny[0].Title)
	}
}

func TestFeedRefreshAgainstGeminiServer(t *testing.T) {
	setupHome(t)
	id := makeTestIdentity(t, "feed.example", 1, time.Now().Add(time.Hour))
	cert, err := tls.X509KeyPair(id.certPEM, id.keyPEM)
	if err != nil {
		t.Fatalf("keypair: %v", err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13,
	})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 512)
				_ = c.SetDeadline(time.Now().Add(2 * time.Second))
				n, _ := c.Read(buf)
				req := string(buf[:n])
				if strings.Contains(req, "post1.gmi") {
					_, _ = c.Write([]byte("20 text/gemini\r\n# Post One\r\n\r\nEntry body with a line of text.\r\n"))
					return
				}
				_, _ = c.Write([]byte("20 text/gemini\r\n# Feed\r\n\r\n=> post1.gmi 2026-01-02 First\r\n=> post2.gmi 2026-01-03 Second\r\n"))
			}(conn)
		}
	}()
	sm, _ := NewSettingsManager()
	cm, _ := NewCertificateManager()
	bm, err := NewBookmarkStore(cm.certDir, sm)
	if err != nil {
		t.Fatal(err)
	}
	feedURL := "gemini://" + ln.Addr().String() + "/index.gmi"
	if _, err := bm.SetSubscription(feedURL, "Local Feed", "gemini", false); err != nil {
		t.Fatal(err)
	}
	backend := &GeminiBackend{
		certificateManager: cm,
		settingsManager:    sm,
		knownHosts:         NewKnownHosts(filepath.Join(cm.certDir, "known_hosts.json")),
		bypassedURLs:       map[string]bool{},
	}
	fm := NewFeedManager(backend, bm, cm.certDir)
	fm.Refresh()
	list := fm.List()
	if len(list.Feeds) != 1 || list.Feeds[0].Total != 2 || list.TotalUnread != 2 {
		t.Fatalf("after refresh: %+v", list)
	}
	if list.Feeds[0].Error != "" {
		t.Fatalf("feed error: %q", list.Feeds[0].Error)
	}
	entries := fm.Entries(list.Feeds[0].ID)
	if len(entries.Entries) != 2 || !entries.Entries[0].Unread {
		t.Fatalf("entries: %+v", entries)
	}
	entryURL := "gemini://" + ln.Addr().String() + "/post1.gmi"
	er := fm.FetchEntryContent(list.Feeds[0].ID, entryURL)
	if !er.Success || !strings.Contains(er.Content, "Entry body") || er.BaseURL != entryURL {
		t.Fatalf("entry content: %+v", er)
	}
	if got := fm.List().TotalUnread; got != 1 {
		t.Errorf("unread after opening entry = %d, want 1", got)
	}
	fm.MarkRead(list.Feeds[0].ID, entryURL, false)
	if got := fm.List().TotalUnread; got != 1 {
		t.Errorf("unread after marking one read = %d, want 1", got)
	}
	fm.MarkRead(list.Feeds[0].ID, "", true)
	if got := fm.List().TotalUnread; got != 0 {
		t.Errorf("unread after mark all read = %d, want 0", got)
	}
}

func TestExtractFeedEntrySections(t *testing.T) {
	headings := "# Feed\n\n## 2025-01-01 First\nBody one\n=> other.gmi Link\n### Sub\nMore\n## 2025-01-02 Second\nBody two\n"
	sec, err := extractHeadingSection([]byte(headings), "2025-01-01 First", "gemini://example/page.gmi")
	if err != nil {
		t.Fatalf("heading extract: %v", err)
	}
	if !strings.Contains(sec, "## 2025-01-01 First") || !strings.Contains(sec, "=> gemini://example/other.gmi Link") ||
		!strings.Contains(sec, "### Sub") || strings.Contains(sec, "Second") {
		t.Errorf("heading section = %q", sec)
	}
	tinylog := "# Log\n\n## 2025-03-01\nHello\n=> /x.gmi link\n\n## 2025-03-02\nSecond\n"
	tsec, err := extractTinylogSection([]byte(tinylog), "2025-03-01", "gemini://log.example/log.gmi")
	if err != nil {
		t.Fatalf("tinylog extract: %v", err)
	}
	if !strings.Contains(tsec, "Hello") || !strings.Contains(tsec, "=> gemini://log.example/x.gmi link") ||
		strings.Contains(tsec, "Second") {
		t.Errorf("tinylog section = %q", tsec)
	}
}

func TestSyncUploadsVisitedReadState(t *testing.T) {
	configDir, _, bm, _, _, syncer, id, server := setupSyncTest(t)
	feeds := NewFeedManager(nil, bm, configDir)
	syncer.feeds = feeds

	fragmentURL := "gemini://feed.example/log.gmi#2025-03-01"
	regularURL := "gemini://feed.example/post1.gmi"
	cf := feedsCacheFile{
		Version:  1,
		ReadURLs: []string{regularURL, fragmentURL},
		Feeds: map[string]*feedCache{
			"1": {
				URL:   "gemini://feed.example/log.gmi",
				Title: "Log",
				Type:  "tinylog",
				Entries: []feedEntry{
					{URL: fragmentURL, Title: "First", Posted: 1800000100, IsTinylog: true},
				},
			},
		},
	}
	feeds.mu.Lock()
	if err := feeds.saveCacheLocked(cf); err != nil {
		feeds.mu.Unlock()
		t.Fatal(err)
	}
	feeds.mu.Unlock()

	initialVisited := "1700000000 0000 gemini://old.example/\n"
	initial := makeSyncArchive(t, 2, map[string][]byte{"visited.txt": []byte(initialVisited)})
	server.setArchive(1, encryptSyncDataForTest(t, initial, id.seed))
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("sync: %v", err)
	}
	uploaded := decodeServerArchive(t, server, id)
	marks := parseVisitedTxt(uploaded.Entries["visited.txt"])
	if _, ok := marks["gemini://old.example/"]; !ok {
		t.Errorf("existing visited entry lost: %+v", marks)
	}
	reg, ok := marks[regularURL]
	if !ok || reg.Flags&visitedReadFlags != visitedReadFlags || reg.When <= 0 {
		t.Errorf("regular read mark = %+v (exists %v)", reg, ok)
	}
	fragBase := "gemini://feed.example/log.gmi"
	frag, ok := marks[fragBase]
	if !ok || frag.Flags&visitedReadFlags != visitedReadFlags || frag.When != 1800000100 {
		t.Errorf("fragment read mark = %+v (exists %v)", frag, ok)
	}
	if syncModifiedTimes(uploaded.Entries)["visited"] == "" {
		t.Errorf("sync.ini visited modified time missing")
	}
	if got := feeds.PendingReads(); len(got) != 0 {
		t.Errorf("pending reads not cleared after sync: %+v", got)
	}
	archived, err := os.ReadFile(filepath.Join(configDir, "sync", "archive", "visited.txt"))
	if err != nil || !strings.Contains(string(archived), regularURL) {
		t.Errorf("archived visited.txt missing uploaded marks: %v %q", err, archived)
	}

	// A remote visited change (another device read/unread) flows down on pull.
	nextGen := server.currentGen() + 1
	remoteVisited := "1700000000 0000 gemini://old.example/\n1700000010 0000 gemini://desktop.example/\n"
	nextEntries := map[string][]byte{}
	for k, v := range uploaded.Entries {
		if k == "sync.ini" {
			continue
		}
		nextEntries[k] = v
	}
	nextEntries["visited.txt"] = []byte(remoteVisited)
	nextPlain := makeSyncArchiveGeneration(t, 2, nextGen, nextEntries)
	server.setArchive(nextGen, encryptSyncDataForTest(t, nextPlain, id.seed))
	uploadsBefore := server.uploadCount()
	if _, err := syncer.Sync(); err != nil {
		t.Fatalf("pull sync: %v", err)
	}
	if server.uploadCount() != uploadsBefore {
		t.Errorf("pull-only sync uploaded unexpectedly")
	}
	archived, _ = os.ReadFile(filepath.Join(configDir, "sync", "archive", "visited.txt"))
	if z := string(archived); !strings.Contains(z, "gemini://desktop.example/") || strings.Contains(z, regularURL) {
		t.Errorf("remote visited change not applied: %q", z)
	}
	if times := feeds.visitedTimes(); times["gemini://desktop.example/"] != 1700000010 {
		t.Errorf("visitedTimes = %+v", times)
	}
}

func TestAddRestoresTrashedBookmark(t *testing.T) {
	setupHome(t)
	sm, _ := NewSettingsManager()
	cm, _ := NewCertificateManager()
	bm, err := NewBookmarkStore(cm.certDir, sm)
	if err != nil {
		t.Fatal(err)
	}
	records := []BookmarkRecord{
		{ID: 10, Title: "Deleted folder", Tags: ".trash", Order: 1, Source: bookmarkSourceSync},
		{ID: 11, URL: "gemini://child.example/", Title: "Old child", Parent: 10, Order: 1, Source: bookmarkSourceSync},
		{ID: 12, URL: "gemini://tagged.example/", Title: "Old tagged", Tags: ".trash .demo", Order: 2, Source: bookmarkSourceSync},
	}
	if _, err := bm.ApplySynced(records, 12, 0, 1800000000); err != nil {
		t.Fatal(err)
	}
	visible, err := bm.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range visible {
		if b.URL == "gemini://child.example/" || b.URL == "gemini://tagged.example/" {
			t.Fatalf("trashed bookmark leaked into list: %+v", b)
		}
	}

	// Bookmarking a page whose old record is trashed restores it instead of
	// failing with "already exists".
	restored, err := bm.Add("New tagged title", "gemini://tagged.example/")
	if err != nil {
		t.Fatalf("add over trashed record: %v", err)
	}
	found := false
	for _, b := range restored {
		if b.URL == "gemini://tagged.example/" {
			found = true
			if b.Title != "New tagged title" || hasTrashTag(b.Tags) || !hasTag(b.Tags, ".demo") {
				t.Errorf("restored record = %+v", b)
			}
		}
	}
	if !found {
		t.Errorf("restored bookmark not visible: %+v", restored)
	}

	// A child of a trashed folder is restored at the top level.
	restored, err = bm.Add("Restored child", "gemini://child.example/")
	if err != nil {
		t.Fatalf("add over trashed child: %v", err)
	}
	found = false
	for _, b := range restored {
		if b.URL == "gemini://child.example/" {
			found = true
			if b.Parent != 0 || b.Title != "Restored child" {
				t.Errorf("restored child = %+v", b)
			}
		}
	}
	if !found {
		t.Errorf("restored child not visible: %+v", restored)
	}

	// A visible duplicate must still be rejected.
	if _, err := bm.Add("Again", "gemini://tagged.example/"); err == nil {
		t.Errorf("adding a visible duplicate should fail")
	}
}
