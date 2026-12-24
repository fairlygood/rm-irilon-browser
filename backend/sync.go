package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	syncIdentityFileName  = "sync-identity.pem"
	syncKeyLabel          = "lagrange-sync-v1"
	syncDataMagic         = "LgSy\x01" // full archive
	syncSupportedFormat   = 2
	maxSyncResponseSize   = 4 << 20
	maxSyncHeaderSize     = 1024
	maxSyncArchiveEntries = 64
	syncRequestTimeout    = 60 * time.Second
	syncDialTimeout       = 20 * time.Second
	syncLogFileName       = "sync.log"
	maxSyncLogSize        = 128 * 1024
)

// SyncState is persisted in <config>/irilon/sync/state.json.
type SyncState struct {
	Server              string   `json:"server,omitempty"`
	IdentityFingerprint string   `json:"identityFingerprint,omitempty"`
	Generation          uint64   `json:"generation,omitempty"`
	LastSync            string   `json:"lastSync,omitempty"`
	LastError           string   `json:"lastError,omitempty"`
	ArchiveSHA256       string   `json:"archiveSha256,omitempty"`
	Files               []string `json:"files,omitempty"`
	BookmarkCount       int      `json:"bookmarkCount,omitempty"`
	IdentityCount       int      `json:"identityCount,omitempty"`
}

// SyncStatus is what the settings page shows.
type SyncStatus struct {
	Enabled             bool      `json:"enabled"`
	Server              string    `json:"server"`
	ServerValid         bool      `json:"serverValid"`
	ServerError         string    `json:"serverError,omitempty"`
	IdentityPath        string    `json:"identityPath"`
	IdentityExists      bool      `json:"identityExists"`
	IdentityValid       bool      `json:"identityValid"`
	IdentityFingerprint string    `json:"identityFingerprint,omitempty"`
	IdentityError       string    `json:"identityError,omitempty"`
	Syncing             bool      `json:"syncing"`
	State               SyncState `json:"state"`
	LogPath             string    `json:"logPath,omitempty"`
	// Set when the sync server certificate has no pinned fingerprint yet (or
	// differs); the UI asks the user to trust it explicitly.
	UntrustedFingerprint string `json:"untrustedFingerprint,omitempty"`
}

// SyncManager implements the Lagrange sync client (read-only pull of the full
// archive: GET /data?<generation>).
type SyncManager struct {
	configDir       string
	settingsManager *SettingsManager
	bookmarkStore   *BookmarkStore
	certManager     *CertificateManager
	knownHosts      *KnownHosts
	feeds           *FeedManager
	mu              sync.Mutex
	logMu           sync.Mutex
	pendingMu       sync.Mutex
	pendingPinKey   string
	pendingFP       string
	syncing         atomic.Bool
}

func NewSyncManager(configDir string, sm *SettingsManager, bs *BookmarkStore, cm *CertificateManager, kh *KnownHosts) *SyncManager {
	return &SyncManager{
		configDir:       configDir,
		settingsManager: sm,
		bookmarkStore:   bs,
		certManager:     cm,
		knownHosts:      kh,
	}
}

func (sm *SyncManager) identityPath() string {
	return filepath.Join(sm.configDir, syncIdentityFileName)
}

func (sm *SyncManager) syncDir() string {
	return filepath.Join(sm.configDir, "sync")
}

func (sm *SyncManager) statePath() string {
	return filepath.Join(sm.syncDir(), "state.json")
}

func (sm *SyncManager) logPath() string {
	return filepath.Join(sm.syncDir(), syncLogFileName)
}

// logf appends a timestamped line to sync.log. The log is capped so it cannot
// grow without bound on the tablet; it never contains key material, plaintext
// archive contents or bookmark data.
func (sm *SyncManager) logf(format string, args ...interface{}) {
	sm.logMu.Lock()
	defer sm.logMu.Unlock()
	dir := sm.syncDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return
	}
	path := sm.logPath()
	if info, err := os.Stat(path); err == nil && info.Size() > maxSyncLogSize {
		if data, err := os.ReadFile(path); err == nil {
			cut := len(data) - maxSyncLogSize/2
			if nl := bytes.IndexByte(data[cut:], '\n'); nl >= 0 {
				cut += nl + 1
			}
			_ = writeFileAtomic(path, data[cut:], 0600)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	line := fmt.Sprintf("%s [sync] %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
	_, _ = f.WriteString(line)
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ---- identity ----------------------------------------------------------------

type syncIdentity struct {
	tlsCert     tls.Certificate
	fingerprint string // SHA-256 of the certificate DER, same as Lagrange/irilon
	seed        []byte // raw 32-byte Ed25519 private key
}

// loadSyncIdentity reads the combined PEM file users get from Lagrange's
// "Export sync identity": a CERTIFICATE block and a PRIVATE KEY block.
func loadSyncIdentity(path string) (*syncIdentity, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("identity file not found: %s", path)
		}
		return nil, fmt.Errorf("failed to read identity file: %v", err)
	}
	if info, statErr := os.Stat(path); statErr == nil {
		if perm := info.Mode().Perm(); perm&0077 != 0 {
			logError("sync identity %s has permissions %o; tightening to 0600", path, perm)
			_ = os.Chmod(path, 0600)
		}
	}
	var certPEM, keyPEM []byte
	rest := raw
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		switch block.Type {
		case "CERTIFICATE":
			if certPEM == nil {
				certPEM = pem.EncodeToMemory(block)
			}
		case "PRIVATE KEY", "EC PRIVATE KEY", "RSA PRIVATE KEY":
			if keyPEM == nil {
				keyPEM = pem.EncodeToMemory(block)
			}
		}
	}
	if certPEM == nil || keyPEM == nil {
		return nil, fmt.Errorf("identity file needs both a CERTIFICATE and a PRIVATE KEY block")
	}
	certBlock, _ := pem.Decode(certPEM)
	keyBlock, _ := pem.Decode(keyPEM)
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, fmt.Errorf("invalid identity certificate: %v", err)
	}
	pub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("sync identity must use an Ed25519 key")
	}
	key, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, fmt.Errorf("invalid identity private key: %v", err)
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("sync identity must use an Ed25519 key")
	}
	if !bytes.Equal(priv.Public().(ed25519.PublicKey), pub) {
		return nil, fmt.Errorf("identity certificate and private key do not match")
	}
	tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("invalid identity certificate/key: %v", err)
	}
	tlsCert.Leaf = cert
	return &syncIdentity{
		tlsCert:     tlsCert,
		fingerprint: sha256Hex(cert.Raw),
		seed:        priv.Seed(),
	}, nil
}

// ---- server URL --------------------------------------------------------------

// parseSyncServer validates a gemini:// server URL and returns host, port
// (default Gemini port 1965) and the base path (without trailing slash).
func parseSyncServer(raw string) (host, port, basePath string, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", "", "", fmt.Errorf("server URL is empty")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", "", "", fmt.Errorf("invalid server URL: %v", err)
	}
	if u.Scheme != "gemini" {
		return "", "", "", fmt.Errorf("server URL must start with gemini://")
	}
	host = u.Hostname()
	if host == "" {
		return "", "", "", fmt.Errorf("server URL has no host")
	}
	port = u.Port()
	if port == "" {
		port = "1965"
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", "", "", fmt.Errorf("invalid server port")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", "", "", fmt.Errorf("server URL must not have a query or fragment")
	}
	basePath = strings.TrimSuffix(u.Path, "/")
	return host, port, basePath, nil
}

// ---- wire protocol -----------------------------------------------------------

func readLineLimited(r *bufio.Reader, max int) (string, error) {
	var b bytes.Buffer
	for {
		chunk, isPrefix, err := r.ReadLine()
		if err != nil {
			return "", err
		}
		if b.Len()+len(chunk) > max {
			return "", fmt.Errorf("line too long")
		}
		b.Write(chunk)
		if !isPrefix {
			return b.String(), nil
		}
	}
}

// syncFetchData performs GET gemini://host[:port]<base>/data?<generation>.
// It returns unchanged=true for status 40. The server certificate is pinned
// on first use in KnownHosts (TOFU) and must be Ed25519 and in date.
type syncUntrustedError struct {
	PinKey      string
	Fingerprint string
}

func (e *syncUntrustedError) Error() string {
	return fmt.Sprintf("sync server certificate is not trusted (fingerprint %s)", e.Fingerprint)
}

// dialSyncServer connects with TLS 1.3, presents the sync identity, and
// validates the server certificate: in date, Ed25519, and matched against the
// pinned fingerprint in KnownHosts. Unlike web browsing, an unknown server is
// NOT auto-pinned here: the first sync must be trusted explicitly by the user.
func dialSyncServer(serverURL string, id *syncIdentity, kh *KnownHosts) (conn *tls.Conn, host, port, basePath string, err error) {
	host, port, basePath, err = parseSyncServer(serverURL)
	if err != nil {
		return nil, "", "", "", err
	}
	cfg := &tls.Config{
		MinVersion:         tls.VersionTLS13,
		ServerName:         host,
		InsecureSkipVerify: true, // verified manually below (TOFU pin + Ed25519 + dates)
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return &id.tlsCert, nil
		},
	}
	dialer := &net.Dialer{Timeout: syncDialTimeout}
	c, err := tls.DialWithDialer(dialer, "tcp", net.JoinHostPort(host, port), cfg)
	if err != nil {
		return nil, "", "", "", fmt.Errorf("failed to connect to sync server: %v", err)
	}
	_ = c.SetDeadline(time.Now().Add(syncRequestTimeout))
	state := c.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		c.Close()
		return nil, "", "", "", fmt.Errorf("sync server sent no certificate")
	}
	serverCert := state.PeerCertificates[0]
	now := time.Now()
	if now.Before(serverCert.NotBefore) || now.After(serverCert.NotAfter) {
		c.Close()
		return nil, "", "", "", fmt.Errorf("sync server certificate is expired or not yet valid")
	}
	if _, ok := serverCert.PublicKey.(ed25519.PublicKey); !ok {
		c.Close()
		return nil, "", "", "", fmt.Errorf("sync server certificate must use an Ed25519 key")
	}
	fp := sha256Hex(serverCert.Raw)
	if kh != nil {
		pinKey := "sync " + host + ":" + port
		stored, err := kh.Get(pinKey)
		if err != nil {
			c.Close()
			return nil, "", "", "", fmt.Errorf("sync server certificate: %v", err)
		}
		if stored == "" {
			c.Close()
			return nil, "", "", "", &syncUntrustedError{PinKey: pinKey, Fingerprint: fp}
		}
		if stored != fp {
			c.Close()
			return nil, "", "", "", fmt.Errorf("sync server certificate: %v", &knownHostsError{Host: pinKey, Stored: stored, Presented: fp})
		}
	}
	return c, host, port, basePath, nil
}

func syncFetchData(serverURL string, id *syncIdentity, kh *KnownHosts, gen uint64) (unchanged bool, newGen uint64, wire []byte, err error) {
	conn, host, port, basePath, err := dialSyncServer(serverURL, id, kh)
	if err != nil {
		return false, 0, nil, err
	}
	defer conn.Close()

	authority := net.JoinHostPort(host, port)
	if port == "1965" {
		authority = host
		if strings.Contains(host, ":") {
			authority = "[" + host + "]"
		}
	}
	req := fmt.Sprintf("gemini://%s%s/data?%d\r\n", authority, basePath, gen)
	if _, err := conn.Write([]byte(req)); err != nil {
		return false, 0, nil, fmt.Errorf("failed to send sync request: %v", err)
	}
	r := bufio.NewReaderSize(conn, 4096)
	header, err := readLineLimited(r, maxSyncHeaderSize)
	if err != nil {
		return false, 0, nil, fmt.Errorf("failed to read sync response: %v", err)
	}
	header = strings.TrimRight(header, "\r")
	if len(header) < 2 {
		return false, 0, nil, fmt.Errorf("malformed sync response")
	}
	status, err := strconv.Atoi(header[:2])
	if err != nil {
		return false, 0, nil, fmt.Errorf("malformed sync status")
	}
	meta := ""
	if len(header) > 3 {
		meta = strings.TrimSpace(header[3:])
	}
	switch status {
	case 40:
		if meta != "unchanged" {
			return false, 0, nil, fmt.Errorf("sync server: %d %s", status, meta)
		}
		return true, 0, nil, nil
	case 20:
		if !strings.HasPrefix(meta, "application/lagrange-sync") {
			return false, 0, nil, fmt.Errorf("unexpected sync response type: %s", meta)
		}
		body, err := io.ReadAll(io.LimitReader(r, maxSyncResponseSize+1))
		if err != nil {
			return false, 0, nil, fmt.Errorf("failed to read sync response body: %v", err)
		}
		if len(body) > maxSyncResponseSize {
			return false, 0, nil, fmt.Errorf("sync response too large")
		}
		nl := bytes.IndexByte(body, '\n')
		if nl <= 0 {
			return false, 0, nil, fmt.Errorf("sync response has no generation line")
		}
		genText := string(body[:nl])
		newGen, err := strconv.ParseUint(genText, 10, 64)
		if err != nil {
			return false, 0, nil, fmt.Errorf("sync response has an invalid generation")
		}
		return false, newGen, body[nl+1:], nil
	default:
		return false, 0, nil, fmt.Errorf("sync server: %d %s", status, meta)
	}
}

// ---- crypto ------------------------------------------------------------------

// deriveSyncKey mirrors Lagrange's key_SyncData(): HMAC-SHA256 with the raw
// Ed25519 private key (32-byte seed) as the HMAC key and the label as data.
func deriveSyncKey(seed []byte) []byte {
	mac := hmac.New(sha256.New, seed)
	mac.Write([]byte(syncKeyLabel))
	return mac.Sum(nil)
}

// decryptSyncData opens a stored sync blob: magic (5) || nonce (12) ||
// ciphertext+tag, with the magic as AAD.
func decryptSyncData(wire, seed []byte) ([]byte, error) {
	magic := []byte(syncDataMagic)
	headerLen := len(magic) + 12 + 16
	if len(wire) < headerLen {
		return nil, fmt.Errorf("sync data is too short")
	}
	if !hmac.Equal(wire[:len(magic)], magic) {
		return nil, fmt.Errorf("sync data has an unexpected magic")
	}
	nonce := wire[len(magic) : len(magic)+12]
	ciphertext := wire[len(magic)+12:]
	block, err := aes.NewCipher(deriveSyncKey(seed))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, magic)
	if err != nil {
		return nil, fmt.Errorf("failed to decrypt sync data: %v", err)
	}
	return plain, nil
}

// ---- archive parsing ---------------------------------------------------------

type iniSection struct {
	Name   string
	Fields map[string]string
}

// parseLagrangeINI parses the TOML subset Lagrange writes: top-level
// key = value pairs followed by [section] tables of key = value pairs.
func parseLagrangeINI(data []byte) (map[string]string, []iniSection, error) {
	top := map[string]string{}
	var sections []iniSection
	cur := -1
	lines := strings.Split(strings.TrimPrefix(string(data), "\ufeff"), "\n")
	for _, rawLine := range lines {
		line := strings.TrimSpace(strings.TrimSuffix(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name := strings.TrimSpace(line[1 : len(line)-1])
			if name == "" {
				return nil, nil, fmt.Errorf("empty section name")
			}
			sections = append(sections, iniSection{Name: name, Fields: map[string]string{}})
			cur = len(sections) - 1
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			return nil, nil, fmt.Errorf("malformed line: %q", line)
		}
		key := strings.ToLower(strings.TrimSpace(line[:eq]))
		valText := stripINIComment(strings.TrimSpace(line[eq+1:]))
		val, err := unquoteINIValue(valText)
		if err != nil {
			return nil, nil, fmt.Errorf("bad value for %s: %v", key, err)
		}
		if cur < 0 {
			top[key] = val
		} else {
			sections[cur].Fields[key] = val
		}
	}
	return top, sections, nil
}

// stripINIComment removes a trailing # comment that is outside a quoted
// string (Lagrange writes dates after created values this way).
func stripINIComment(v string) string {
	inQuotes := false
	escaped := false
	for i := 0; i < len(v); i++ {
		c := v[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuotes {
			escaped = true
			continue
		}
		if c == '"' {
			inQuotes = !inQuotes
			continue
		}
		if c == '#' && !inQuotes && (i == 0 || v[i-1] == ' ' || v[i-1] == '\t') {
			return strings.TrimSpace(v[:i])
		}
	}
	return strings.TrimSpace(v)
}

// unquoteINIValue decodes a basic TOML string ("...") or returns a bare
// value (numbers, hex) unchanged.
func unquoteINIValue(v string) (string, error) {
	if strings.HasPrefix(v, "\"") {
		if len(v) < 2 || !strings.HasSuffix(v, "\"") {
			return "", fmt.Errorf("unterminated string")
		}
		unq, err := strconv.Unquote(v)
		if err != nil {
			// Lagrange quotes end up as standard TOML strings; tolerate a
			// minimal escape set if strconv rejects something exotic.
			return manualUnquote(v[1 : len(v)-1]), nil
		}
		return unq, nil
	}
	return v, nil
}

func manualUnquote(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case '"':
				b.WriteByte('"')
			case '\\':
				b.WriteByte('\\')
			default:
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

type syncArchiveIdentity struct {
	Fingerprint string
	Notes       string
	UseURLs     []string
	CertPEM     string
	KeyPEM      string
}

type syncArchive struct {
	Format        int
	Generation    uint64
	MaxBookmarkID uint32
	RecentFolder  uint32
	Entries       map[string][]byte
	Bookmarks     []BookmarkRecord
	Identities    []syncArchiveIdentity
}

func safeArchiveEntryName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	if strings.ContainsAny(name, "/\\") || strings.Contains(name, "..") {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// parseSyncArchive opens the decrypted ZIP, validates sync.ini format, and
// parses the native bookmarks.ini and identities.ini files. Every safe entry
// is kept in Entries so the app stores everything the server offers.
func parseSyncArchive(zipData []byte) (*syncArchive, error) {
	zr, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return nil, fmt.Errorf("sync archive is not a valid zip: %v", err)
	}
	if len(zr.File) > maxSyncArchiveEntries {
		return nil, fmt.Errorf("sync archive has too many entries")
	}
	archive := &syncArchive{Entries: map[string][]byte{}}
	for _, f := range zr.File {
		name := f.Name
		if !safeArchiveEntryName(name) {
			return nil, fmt.Errorf("unsafe sync archive entry name: %q", name)
		}
		if f.UncompressedSize64 > maxSyncResponseSize {
			return nil, fmt.Errorf("sync archive entry %s is too large", name)
		}
		if _, dup := archive.Entries[name]; dup {
			return nil, fmt.Errorf("duplicate sync archive entry %s", name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, fmt.Errorf("failed to open sync archive entry %s: %v", name, err)
		}
		data, err := io.ReadAll(io.LimitReader(rc, maxSyncResponseSize+1))
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("failed to read sync archive entry %s: %v", name, err)
		}
		if len(data) > maxSyncResponseSize {
			return nil, fmt.Errorf("sync archive entry %s is too large", name)
		}
		archive.Entries[name] = data
	}
	metaData, ok := archive.Entries["sync.ini"]
	if !ok {
		return nil, fmt.Errorf("sync archive is missing sync.ini")
	}
	metaTop, _, err := parseLagrangeINI(metaData)
	if err != nil {
		return nil, fmt.Errorf("invalid sync.ini: %v", err)
	}
	format, err := strconv.Atoi(metaTop["format"])
	if err != nil {
		return nil, fmt.Errorf("sync archive has no format version")
	}
	if format != syncSupportedFormat {
		return nil, fmt.Errorf("unsupported sync archive format %d (this app supports %d)", format, syncSupportedFormat)
	}
	archive.Format = format
	if g, ok := metaTop["generation"]; ok {
		if v, err := strconv.ParseUint(g, 10, 64); err == nil {
			archive.Generation = v
		}
	}
	if m, ok := metaTop["maxbookmarkid"]; ok {
		if v, err := strconv.ParseUint(m, 10, 64); err == nil && v <= 0xffffffff {
			archive.MaxBookmarkID = uint32(v)
		}
	}

	if bmData, ok := archive.Entries["bookmarks.ini"]; ok {
		bookmarks, recent, maxID, err := parseBookmarksINI(bmData)
		if err != nil {
			return nil, fmt.Errorf("invalid bookmarks.ini: %v", err)
		}
		archive.Bookmarks = bookmarks
		archive.RecentFolder = recent
		if maxID > archive.MaxBookmarkID {
			archive.MaxBookmarkID = maxID
		}
	}
	if identData, ok := archive.Entries["identities.ini"]; ok {
		idents, err := parseIdentitiesINI(identData)
		if err != nil {
			return nil, fmt.Errorf("invalid identities.ini: %v", err)
		}
		archive.Identities = idents
	}
	return archive, nil
}

func parseBookmarksINI(data []byte) ([]BookmarkRecord, uint32, uint32, error) {
	top, sections, err := parseLagrangeINI(data)
	if err != nil {
		return nil, 0, 0, err
	}
	var recent, maxID uint32
	if v, ok := top["recentfolder"]; ok {
		if n, err := strconv.ParseUint(v, 10, 64); err == nil && n <= 0xffffffff {
			recent = uint32(n)
		}
	}
	records := make([]BookmarkRecord, 0, len(sections))
	for _, sec := range sections {
		id, err := strconv.ParseUint(sec.Name, 10, 32)
		if err != nil || id == 0 {
			return nil, 0, 0, fmt.Errorf("invalid bookmark ID %q", sec.Name)
		}
		if uint32(id) > maxID {
			maxID = uint32(id)
		}
		rec := BookmarkRecord{
			ID:      uint32(id),
			URL:     sec.Fields["url"],
			Title:   sec.Fields["title"],
			Tags:    sec.Fields["tags"],
			Created: 0,
		}
		if v := sec.Fields["icon"]; v != "" {
			n, err := strconv.ParseInt(v, 0, 64)
			if err != nil {
				return nil, 0, 0, fmt.Errorf("bookmark %d has invalid icon %q", id, v)
			}
			rec.Icon = n
		}
		if v := sec.Fields["created"]; v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return nil, 0, 0, fmt.Errorf("bookmark %d has invalid created %q", id, v)
			}
			rec.Created = n
		}
		if v := sec.Fields["originalurl"]; v != "" {
			rec.OriginalURL = v
		}
		if v := sec.Fields["notes"]; v != "" {
			rec.Notes = v
		}
		if v := sec.Fields["identity"]; v != "" {
			rec.Identity = v
		}
		if v := sec.Fields["parent"]; v != "" {
			n, err := strconv.ParseUint(v, 10, 32)
			if err != nil {
				return nil, 0, 0, fmt.Errorf("bookmark %d has invalid parent %q", id, v)
			}
			rec.Parent = uint32(n)
		}
		if v := sec.Fields["order"]; v != "" {
			n, err := strconv.ParseInt(v, 10, 32)
			if err != nil {
				return nil, 0, 0, fmt.Errorf("bookmark %d has invalid order %q", id, v)
			}
			rec.Order = int32(n)
		}
		records = append(records, rec)
	}
	return records, recent, maxID, nil
}

func parseIdentitiesINI(data []byte) ([]syncArchiveIdentity, error) {
	_, sections, err := parseLagrangeINI(data)
	if err != nil {
		return nil, err
	}
	out := make([]syncArchiveIdentity, 0, len(sections))
	for _, sec := range sections {
		fp := strings.ToLower(strings.TrimSpace(sec.Name))
		if len(fp) != 64 {
			continue // not a certificate fingerprint; ignore unknown tables
		}
		if _, err := hex.DecodeString(fp); err != nil {
			continue
		}
		ident := syncArchiveIdentity{
			Fingerprint: fp,
			Notes:       sec.Fields["notes"],
			CertPEM:     sec.Fields["cert"],
			KeyPEM:      sec.Fields["key"],
		}
		if ident.CertPEM == "" || ident.KeyPEM == "" {
			continue
		}
		for _, line := range strings.Split(sec.Fields["useurls"], "\n") {
			if line = strings.TrimSpace(line); line != "" {
				ident.UseURLs = append(ident.UseURLs, line)
			}
		}
		out = append(out, ident)
	}
	return out, nil
}

// ---- storing the archive -----------------------------------------------------

func (sm *SyncManager) loadState() SyncState {
	var st SyncState
	data, err := os.ReadFile(sm.statePath())
	if err != nil {
		return st
	}
	if err := json.Unmarshal(data, &st); err != nil {
		logError("sync state: %v", err)
		return SyncState{}
	}
	return st
}

func (sm *SyncManager) saveState(st SyncState) error {
	if err := os.MkdirAll(sm.syncDir(), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(sm.statePath(), data, 0600)
}

// storeArchive writes every native file plus the original decrypted archive
// (base.zip) under <config>/irilon/sync/. Validation has already happened.
func (sm *SyncManager) storeArchive(archive *syncArchive, rawZip []byte, gen uint64, server, fp string) error {
	dir := sm.syncDir()
	archiveDir := filepath.Join(dir, "archive")
	if err := os.MkdirAll(archiveDir, 0700); err != nil {
		return err
	}
	names := make([]string, 0, len(archive.Entries))
	for name := range archive.Entries {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !safeArchiveEntryName(name) {
			return fmt.Errorf("unsafe archive entry %q", name)
		}
		if err := writeFileAtomic(filepath.Join(archiveDir, name), archive.Entries[name], 0600); err != nil {
			return err
		}
	}
	// Remove files that the server no longer offers (only inside archive/).
	if existing, err := os.ReadDir(archiveDir); err == nil {
		want := map[string]bool{}
		for _, n := range names {
			want[n] = true
		}
		for _, e := range existing {
			if !e.IsDir() && !want[e.Name()] {
				os.Remove(filepath.Join(archiveDir, e.Name()))
			}
		}
	}
	if err := writeFileAtomic(filepath.Join(dir, "base.zip"), rawZip, 0600); err != nil {
		return err
	}
	bookmarkCount := 0
	for _, rec := range archive.Bookmarks {
		if rec.URL != "" {
			bookmarkCount++
		}
	}
	st := SyncState{
		Server:              server,
		IdentityFingerprint: fp,
		Generation:          gen,
		LastSync:            time.Now().UTC().Format(time.RFC3339),
		ArchiveSHA256:       sha256Hex(rawZip),
		Files:               names,
		BookmarkCount:       bookmarkCount,
		IdentityCount:       len(archive.Identities),
	}
	return sm.saveState(st)
}

// ---- identity import ---------------------------------------------------------

// UpsertCertificate adds or updates a certificate in certificates.json,
// keyed by fingerprint.
func (cm *CertificateManager) UpsertCertificate(c Certificate) error {
	cm.mutex.Lock()
	defer cm.mutex.Unlock()
	data, err := os.ReadFile(cm.assocFilePath)
	if err != nil {
		return err
	}
	var certData struct {
		Certificates []Certificate     `json:"certificates"`
		Associations map[string]string `json:"associations"`
	}
	if err := json.Unmarshal(data, &certData); err != nil {
		return err
	}
	if certData.Associations == nil {
		certData.Associations = map[string]string{}
	}
	updated := false
	for i := range certData.Certificates {
		if certData.Certificates[i].Fingerprint == c.Fingerprint {
			certData.Certificates[i] = c
			updated = true
			break
		}
	}
	if !updated {
		certData.Certificates = append(certData.Certificates, c)
	}
	out, err := json.MarshalIndent(certData, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(cm.assocFilePath, out, 0600)
}

// AddAssociationIfMissing records domain -> fingerprint without overwriting
// an existing choice the user made.
func (cm *CertificateManager) AddAssociationIfMissing(domain, fingerprint string) error {
	if domain == "" || fingerprint == "" {
		return nil
	}
	cm.mutex.Lock()
	defer cm.mutex.Unlock()
	data, err := os.ReadFile(cm.assocFilePath)
	if err != nil {
		return err
	}
	var certData struct {
		Certificates []Certificate     `json:"certificates"`
		Associations map[string]string `json:"associations"`
	}
	if err := json.Unmarshal(data, &certData); err != nil {
		return err
	}
	if certData.Associations == nil {
		certData.Associations = map[string]string{}
	}
	if _, exists := certData.Associations[domain]; exists {
		return nil
	}
	certData.Associations[domain] = fingerprint
	out, err := json.MarshalIndent(certData, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(cm.assocFilePath, out, 0600)
}

// importSyncIdentities adds the synced Lagrange identities to the local
// certificate store (additive: local identities are never deleted).
func (sm *SyncManager) importSyncIdentities(idents []syncArchiveIdentity) int {
	imported := 0
	for _, ident := range idents {
		certPEM := []byte(ident.CertPEM)
		keyPEM := []byte(ident.KeyPEM)
		if certPEM == nil || keyPEM == nil {
			continue
		}
		tlsCert, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			logError("sync identity %s: invalid certificate/key: %v", ident.Fingerprint, err)
			continue
		}
		if len(tlsCert.Certificate) == 0 {
			continue
		}
		leaf, err := x509.ParseCertificate(tlsCert.Certificate[0])
		if err != nil {
			logError("sync identity %s: invalid certificate: %v", ident.Fingerprint, err)
			continue
		}
		fp := sha256Hex(leaf.Raw)
		if fp != ident.Fingerprint {
			logError("sync identity %s: fingerprint does not match certificate (%s)", ident.Fingerprint, fp)
			continue
		}
		cert := Certificate{
			Subject:     leaf.Subject.String(),
			Issuer:      leaf.Issuer.String(),
			NotBefore:   leaf.NotBefore.Format(time.RFC3339),
			NotAfter:    leaf.NotAfter.Format(time.RFC3339),
			Fingerprint: fp,
			CertPEM:     string(certPEM),
			KeyPEM:      string(keyPEM),
		}
		if err := sm.certManager.UpsertCertificate(cert); err != nil {
			logError("sync identity %s: %v", fp, err)
			continue
		}
		for _, useURL := range ident.UseURLs {
			u, err := url.Parse(useURL)
			if err != nil || u.Hostname() == "" {
				continue
			}
			if err := sm.certManager.AddAssociationIfMissing(u.Hostname(), fp); err != nil {
				logError("sync identity %s: association: %v", fp, err)
			}
		}
		imported++
	}
	return imported
}

// ---- manager status and sync -------------------------------------------------

// Status describes configuration and last sync state for the settings page.
func (sm *SyncManager) Status() SyncStatus {
	status := SyncStatus{Syncing: sm.syncing.Load()}
	if sm.settingsManager != nil {
		if settings, err := sm.settingsManager.LoadSettings(); err == nil {
			status.Enabled = settings.SyncEnabled
			status.Server = settings.SyncServer
		}
	}
	status.IdentityPath = sm.identityPath()
	if _, err := os.Stat(status.IdentityPath); err == nil {
		status.IdentityExists = true
		if id, err := loadSyncIdentity(status.IdentityPath); err == nil {
			status.IdentityValid = true
			status.IdentityFingerprint = id.fingerprint
		} else {
			status.IdentityError = err.Error()
		}
	} else {
		status.IdentityError = "identity file not found"
	}
	if strings.TrimSpace(status.Server) != "" {
		if _, _, _, err := parseSyncServer(status.Server); err == nil {
			status.ServerValid = true
		} else {
			status.ServerError = err.Error()
		}
	}
	status.State = sm.loadState()
	status.LogPath = sm.logPath()
	sm.pendingMu.Lock()
	status.UntrustedFingerprint = sm.pendingFP
	sm.pendingMu.Unlock()
	return status
}

// Sync pulls the full archive once (serialized; concurrent calls are refused).
func (sm *SyncManager) Sync() (SyncStatus, error) {
	if !sm.syncing.CompareAndSwap(false, true) {
		return sm.Status(), fmt.Errorf("sync already running")
	}
	sm.mu.Lock()
	err := sm.syncOnce()
	sm.mu.Unlock()
	if err != nil {
		sm.logf("FAILED: %v", err)
		logError("sync failed: %v", err)
		sm.pendingMu.Lock()
		sm.pendingPinKey = ""
		sm.pendingFP = ""
		var untrusted *syncUntrustedError
		if errors.As(err, &untrusted) {
			sm.pendingPinKey = untrusted.PinKey
			sm.pendingFP = untrusted.Fingerprint
		}
		sm.pendingMu.Unlock()
		st := sm.loadState()
		st.LastError = err.Error()
		if saveErr := sm.saveState(st); saveErr != nil {
			logError("sync: saving error state: %v", saveErr)
		}
	} else {
		sm.pendingMu.Lock()
		sm.pendingPinKey = ""
		sm.pendingFP = ""
		sm.pendingMu.Unlock()
	}
	sm.syncing.Store(false)
	return sm.Status(), err
}

// TrustPendingServer pins the fingerprint offered by the last untrusted sync
// server so the next sync can proceed.
func (sm *SyncManager) TrustPendingServer() error {
	sm.pendingMu.Lock()
	pinKey, fp := sm.pendingPinKey, sm.pendingFP
	sm.pendingMu.Unlock()
	if pinKey == "" || fp == "" {
		return fmt.Errorf("no server certificate is waiting for trust")
	}
	if sm.knownHosts == nil {
		return fmt.Errorf("known hosts store unavailable")
	}
	if err := sm.knownHosts.Trust(pinKey, fp); err != nil {
		return err
	}
	sm.logf("user trusted sync server certificate %s for %s", fp[:16], pinKey)
	sm.pendingMu.Lock()
	sm.pendingPinKey = ""
	sm.pendingFP = ""
	sm.pendingMu.Unlock()
	return nil
}

// backupBeforeApply keeps one previous copy of bookmarks.json and base.zip
// so a mistaken deletion or bad merge can be rolled back by hand. Best effort:
// a backup failure is logged but does not block the sync.
func (sm *SyncManager) backupBeforeApply() {
	copies := [][2]string{
		{filepath.Join(sm.configDir, "bookmarks.json"), filepath.Join(sm.configDir, "bookmarks.json.prev")},
		{filepath.Join(sm.syncDir(), "base.zip"), filepath.Join(sm.syncDir(), "base.zip.prev")},
	}
	for _, pair := range copies {
		data, err := os.ReadFile(pair[0])
		if err != nil {
			continue
		}
		if err := writeFileAtomic(pair[1], data, 0600); err != nil {
			logError("sync backup %s: %v", pair[1], err)
		}
	}
}

func (sm *SyncManager) loadBaseArchive() (*syncArchive, error) {
	data, err := os.ReadFile(filepath.Join(sm.syncDir(), "base.zip"))
	if err != nil {
		return nil, err
	}
	archive, err := parseSyncArchive(data)
	if err != nil {
		return nil, err
	}
	return archive, nil
}

func emptySyncArchive() *syncArchive {
	return &syncArchive{
		Format: syncSupportedFormat,
		Entries: map[string][]byte{
			"sync.ini": []byte("format = 2\ngeneration = 0\nmaxbookmarkid = 0\n\n[modified]\n"),
		},
	}
}

func copySyncEntries(in map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(in)+2)
	for k, v := range in {
		cp := make([]byte, len(v))
		copy(cp, v)
		out[k] = cp
	}
	return out
}

// syncOnce performs a two-way sync of bookmarks and feed read state: download
// the remote archive, three-way merge bookmarks (base/local/remote), fold
// pending local feed reads into visited.txt, upload the merged archive when it
// differs from the remote, and apply the result locally. Other native files
// (books, identities, trusted, snippets, sitespec) are preserved verbatim from
// the remote archive; identities are also imported locally.
func (sm *SyncManager) syncOnce() error {
	settings, err := sm.settingsManager.LoadSettings()
	if err != nil {
		return fmt.Errorf("failed to load settings: %v", err)
	}
	server := strings.TrimSpace(settings.SyncServer)
	if server == "" {
		return fmt.Errorf("sync server is not configured")
	}
	if _, _, _, err := parseSyncServer(server); err != nil {
		return err
	}
	id, err := loadSyncIdentity(sm.identityPath())
	if err != nil {
		return err
	}
	st := sm.loadState()
	knownGen := st.Generation
	var baseArchive *syncArchive
	if st.Server != server || st.IdentityFingerprint != id.fingerprint {
		// Different account or server: the old generation and base are meaningless.
		if st.Server != "" || st.IdentityFingerprint != "" {
			sm.logf("account/server changed: resetting generation (was %d)", knownGen)
		}
		knownGen = 0
	} else if knownGen > 0 {
		base, err := sm.loadBaseArchive()
		if err != nil {
			sm.logf("base archive unavailable (%v); refetching full archive", err)
			knownGen = 0
		} else {
			baseArchive = base
		}
	}
	sm.logf("start: server=%s identity=%s known_generation=%d", server, id.fingerprint[:16], knownGen)

	for attempt := 0; attempt < 3; attempt++ {
		unchanged, serverGen, wire, err := syncFetchData(server, id, sm.knownHosts, knownGen)
		if err != nil {
			return err
		}
		var remote *syncArchive
		var remotePlain []byte
		remoteGen := knownGen
		if unchanged {
			sm.logf("up to date with server (generation %d)", knownGen)
			if baseArchive != nil {
				remote = baseArchive
			} else {
				remote = emptySyncArchive()
			}
		} else {
			if serverGen < knownGen {
				return fmt.Errorf("sync server generation went backwards (%d after %d)", serverGen, knownGen)
			}
			remoteGen = serverGen
			if serverGen == 0 && len(wire) == 0 {
				sm.logf("server has no data yet (generation 0)")
				remote = emptySyncArchive()
			} else {
				sm.logf("downloaded generation %d (%d bytes encrypted)", serverGen, len(wire))
				plain, err := decryptSyncData(wire, id.seed)
				if err != nil {
					return err
				}
				archive, err := parseSyncArchive(plain)
				if err != nil {
					return err
				}
				if archive.Generation != 0 && archive.Generation != serverGen {
					return fmt.Errorf("sync archive generation %d does not match server generation %d", archive.Generation, serverGen)
				}
				remote = archive
				remotePlain = plain
			}
		}
		remoteModified := syncModifiedBookmarks(remote.Entries)

		var localRecords []BookmarkRecord
		var localMax, localRecent uint32
		var localModified int64
		if sm.bookmarkStore != nil {
			localRecords, localMax, localRecent, localModified, err = sm.bookmarkStore.Snapshot()
			if err != nil {
				return fmt.Errorf("failed to load local bookmarks: %v", err)
			}
		}
		var baseRecords []BookmarkRecord
		var baseMax uint32
		if baseArchive != nil {
			baseRecords = baseArchive.Bookmarks
			baseMax = baseArchive.MaxBookmarkID
		}
		maxID := baseMax
		if localMax > maxID {
			maxID = localMax
		}
		if remote.MaxBookmarkID > maxID {
			maxID = remote.MaxBookmarkID
		}
		merged, mergedMax, mergedModified, bookmarksChanged, err := mergeBookmarks(
			baseRecords, localRecords, remote.Bookmarks, maxID, localModified, remoteModified)
		if err != nil {
			return err
		}
		var pendingReads []pendingRead
		if sm.feeds != nil {
			pendingReads = sm.feeds.PendingReads()
		}
		visited := parseVisitedTxt(remote.Entries["visited.txt"])
		visitedChanged := false
		var visitedModified int64
		if len(pendingReads) > 0 {
			now := time.Now().Unix()
			if applyPendingReads(visited, pendingReads, now) {
				visitedChanged = true
				visitedModified = now
			}
		}
		changed := bookmarksChanged || visitedChanged
		sm.logf("merge: base=%d local=%d remote=%d -> %d bookmarks (changed=%v, local_modified=%d remote_modified=%d, visited_pending=%d visited_changed=%v)",
			len(baseRecords), len(localRecords), len(remote.Bookmarks), len(merged), bookmarksChanged, localModified, remoteModified, len(pendingReads), visitedChanged)

		finalArchive := remote
		finalGen := remoteGen
		var finalPlain []byte
		if remotePlain != nil {
			finalPlain = remotePlain
		}
		if changed {
			entries := copySyncEntries(remote.Entries)
			recent := remote.RecentFolder
			if recent == 0 {
				recent = localRecent
			}
			if bookmarksChanged {
				entries["bookmarks.ini"] = serializeBookmarksINI(merged, recent)
			}
			if visitedChanged {
				entries["visited.txt"] = serializeVisitedTxt(visited)
			}
			newGen := remoteGen + 1
			entries["sync.ini"] = serializeSyncINI(entries, newGen, mergedMax, mergedModified, visitedModified)
			plain, err := buildSyncArchiveZip(entries)
			if err != nil {
				return fmt.Errorf("failed to build sync archive: %v", err)
			}
			// Validate our own output before uploading (roundtrip safeguard).
			archived, err := parseSyncArchive(plain)
			if err != nil {
				return fmt.Errorf("built sync archive failed validation: %v", err)
			}
			if archived.Generation != newGen {
				return fmt.Errorf("built sync archive has generation %d, expected %d", archived.Generation, newGen)
			}
			wireOut, err := encryptSyncArchive(plain, id.seed)
			if err != nil {
				return fmt.Errorf("failed to encrypt sync archive: %v", err)
			}
			newServerGen, stale, err := uploadSyncData(server, id, sm.knownHosts, remoteGen, wireOut)
			if err != nil {
				return err
			}
			if stale {
				sm.logf("upload was stale at generation %d (another client uploaded); retrying merge", remoteGen)
				knownGen = remoteGen
				continue
			}
			if newServerGen != newGen {
				return fmt.Errorf("sync server assigned generation %d, expected %d", newServerGen, newGen)
			}
			sm.logf("uploaded generation %d (%d bytes encrypted)", newServerGen, len(wireOut))
			finalArchive = archived
			finalPlain = plain
			finalGen = newServerGen
		}

		imported := sm.importSyncIdentities(finalArchive.Identities)
		if imported != len(finalArchive.Identities) {
			sm.logf("WARNING: imported %d of %d identities (see stderr for details)", imported, len(finalArchive.Identities))
			logError("sync: imported %d of %d identities", imported, len(finalArchive.Identities))
		}
		sm.backupBeforeApply()
		if sm.bookmarkStore != nil {
			if _, err := sm.bookmarkStore.ApplySynced(merged, mergedMax, finalArchive.RecentFolder, mergedModified); err != nil {
				return fmt.Errorf("failed to save synced bookmarks: %v", err)
			}
		}
		if finalPlain != nil {
			if err := sm.storeArchive(finalArchive, finalPlain, finalGen, server, id.fingerprint); err != nil {
				return fmt.Errorf("failed to store sync archive: %v", err)
			}
		} else {
			// Archive unchanged (and nothing uploaded): just refresh state.
			now := time.Now().UTC().Format(time.RFC3339)
			st.Server = server
			st.IdentityFingerprint = id.fingerprint
			st.Generation = finalGen
			st.LastSync = now
			st.LastError = ""
			if err := sm.saveState(st); err != nil {
				return err
			}
		}
		if sm.feeds != nil && len(pendingReads) > 0 {
			sm.feeds.AcknowledgePendingReads(pendingReads)
		}
		sm.logf("done: generation %d, bookmarks=%d identities=%d, visited_reads=%d", finalGen, len(merged), imported, len(pendingReads))
		return nil
	}
	return fmt.Errorf("sync upload kept conflicting with another client (stale); try again")
}

// ---- frontend messages -------------------------------------------------------

type syncResponseMessage struct {
	Success bool       `json:"success"`
	Error   string     `json:"error,omitempty"`
	Message string     `json:"message,omitempty"`
	Status  SyncStatus `json:"status"`
}

func sendSyncStatus(replier *BackendReplier, msgType uint32, status SyncStatus) {
	data, err := json.Marshal(status)
	if err != nil {
		return
	}
	if err := replier.SendMessage(msgType, string(data)); err != nil {
		logError("%v", err)
	}
}

func (b *GeminiBackend) handleSyncStatus(replier *BackendReplier) {
	if b.syncManager == nil {
		sendSyncStatus(replier, SYNC_RESPONSE, SyncStatus{})
		return
	}
	sendSyncStatus(replier, SYNC_STATUS_RESPONSE, b.syncManager.Status())
}

// handleSyncNow runs a sync in the calling goroutine and reports the result.
func (b *GeminiBackend) handleSyncNow(replier *BackendReplier) {
	if b.syncManager == nil {
		sendSyncStatus(replier, SYNC_RESPONSE, SyncStatus{})
		return
	}
	status, err := b.syncManager.Sync()
	resp := syncResponseMessage{Success: err == nil, Status: status}
	if err != nil {
		resp.Error = err.Error()
	} else {
		resp.Message = "Synced"
	}
	data, mErr := json.Marshal(resp)
	if mErr != nil {
		return
	}
	if sErr := replier.SendMessage(SYNC_RESPONSE, string(data)); sErr != nil {
		logError("%v", sErr)
	}
	if err == nil && b.bookmarkStore != nil {
		if bookmarks, lErr := b.bookmarkStore.List(); lErr == nil {
			b.sendBookmarkResponse(replier, BookmarkResponse{Success: true, Bookmarks: bookmarks})
		}
	}
}

// handleSyncTrust pins the pending server certificate, then runs a sync.
func (b *GeminiBackend) handleSyncTrust(replier *BackendReplier) {
	if b.syncManager == nil {
		sendSyncStatus(replier, SYNC_RESPONSE, SyncStatus{})
		return
	}
	if err := b.syncManager.TrustPendingServer(); err != nil {
		status := b.syncManager.Status()
		resp := syncResponseMessage{Success: false, Error: err.Error(), Status: status}
		data, _ := json.Marshal(resp)
		_ = replier.SendMessage(SYNC_RESPONSE, string(data))
		return
	}
	b.handleSyncNow(replier)
}

// maybeAutoSync pulls once per app launch when sync is enabled and configured.
func (b *GeminiBackend) maybeAutoSync(replier *BackendReplier) {
	if b.syncManager == nil || !b.autoSyncStarted.CompareAndSwap(false, true) {
		return
	}
	settings, err := b.settingsManager.LoadSettings()
	if err != nil || !settings.SyncEnabled || strings.TrimSpace(settings.SyncServer) == "" {
		return
	}
	if _, err := os.Stat(b.syncManager.identityPath()); err != nil {
		return
	}
	go b.handleSyncNow(replier)
}
