package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// System message types
	MSG_SYSTEM_TERMINATE       = 0xFFFFFFFF
	MSG_SYSTEM_NEW_COORDINATOR = 0xFFFFFFFE

	// Application message types
	GEMINI_REQUEST        = 1 // fetch (network); updates the page cache
	GEMINI_REQUEST_CACHED = 2 // fetch preferring the page cache (back/forward/restore)
	GEMINI_RESPONSE       = 101

	// Bookmark message types
	BOOKMARK_ADD         = 201
	BOOKMARK_REMOVE      = 202
	BOOKMARK_LIST        = 203
	BOOKMARK_UPDATE      = 204 // edit title / move to another folder
	BOOKMARK_ADD_FOLDER  = 205 // create a new folder
	BOOKMARK_SUBSCRIBE   = 206 // subscribe to a feed page (Lagrange tags)
	BOOKMARK_UNSUBSCRIBE = 207 // remove feed subscription tags
	BOOKMARK_RESPONSE    = 301

	// Input message types
	INPUT_REQUEST  = 401 // Backend requests input from frontend
	INPUT_RESPONSE = 402 // Frontend responds with input data
	INPUT_CANCEL   = 403 // Frontend cancels input request

	// Certificate message types
	CERTIFICATE_LIST              = 601
	CERTIFICATE_ADD               = 602
	CERTIFICATE_REMOVE            = 603
	CERTIFICATE_GENERATE          = 604
	CERTIFICATE_RESPONSE          = 605
	CERTIFICATE_SELECT            = 606 // Backend requests certificate selection
	CERTIFICATE_SELECT_RESPONSE   = 607 // Frontend responds with selected certificate
	CERTIFICATE_LIST_ASSOCIATIONS = 608 // Request list of certificate associations
	CERTIFICATE_DISASSOCIATE      = 609 // Remove domain-certificate association
	CERTIFICATE_EXPIRED           = 610 // Certificate has expired
	CERTIFICATE_BYPASS            = 611 // User chose to bypass certificate validation
	CERTIFICATE_CHANGED           = 612 // Backend asks frontend to confirm a changed certificate fingerprint
	CERTIFICATE_TRUST_NEW         = 613 // Frontend trusts the new fingerprint for a host
	CERTIFICATE_ASSOCIATIONS      = 614 // Associations list/update without reloading the page

	// Trusted-host / bypass management
	KNOWN_HOSTS_LIST     = 615 // Frontend requests the TOFU pinned host list
	KNOWN_HOSTS_RESPONSE = 616 // Backend sends {hosts: {host: fingerprint}}
	KNOWN_HOST_FORGET    = 617 // Frontend forgets a pinned host's fingerprint
	BYPASS_REMOVE        = 618 // Frontend removes a host from the certificate bypass list
	PAGE_INFO_GET        = 619 // Frontend requests info about the current page (host, pinned fingerprint)
	PAGE_INFO_RESPONSE   = 620 // Backend sends page info

	// Settings message types
	SETTINGS_GET      = 701 // Frontend requests current settings
	SETTINGS_SAVE     = 702 // Frontend sends updated settings
	SETTINGS_RESPONSE = 703 // Backend sends current settings

	// Session persistence (history + last shown page)
	SESSION_GET      = 801 // Frontend requests the saved session
	SESSION_RESPONSE = 802 // Backend sends the saved session
	SESSION_SAVE     = 803 // Frontend sends the updated session

	// Lagrange sync client
	SYNC_STATUS_GET      = 901 // Frontend requests sync configuration/status
	SYNC_STATUS_RESPONSE = 902 // Backend sends sync status
	SYNC_NOW             = 903 // Frontend asks to run a sync immediately
	SYNC_RESPONSE        = 904 // Backend reports sync result + status
	SYNC_TRUST_SERVER    = 905 // Frontend trusts the pending sync server fingerprint

	// Feeds
	FEEDS_GET             = 911 // Frontend requests subscribed feed list
	FEEDS_RESPONSE        = 912 // Backend sends feed list with unread counts
	FEED_ENTRIES_GET      = 913 // Frontend requests entries of one subscription
	FEED_ENTRIES_RESPONSE = 914 // Backend sends entries
	FEEDS_REFRESH         = 915 // Frontend asks to refresh all subscriptions
	FEED_MARK_READ        = 916 // Frontend marks an entry / feed read
	FEED_ENTRY_GET        = 917 // Frontend opens one entry in the in-feed reader
	FEED_ENTRY_RESPONSE   = 918 // Backend sends entry gemtext and base URL

	// Inline image message types
	INLINE_IMAGE_REQUEST  = 150 // Frontend requests inline image fetch
	INLINE_IMAGE_RESPONSE = 151 // Backend sends inline image data

	// Maximum package size (10MB)
	MAX_PACKAGE_SIZE = 10485760
)

// MessageHeader represents the 8-byte header for AppLoad messages
type MessageHeader struct {
	MsgType uint32 // Message type identifier
	Length  uint32 // Length of content in bytes
}

// Message represents a complete AppLoad message
type Message struct {
	MsgType uint32
	Content string
}

// Bookmark represents a saved URL (or folder) with metadata
type Bookmark struct {
	ID        uint32 `json:"id,omitempty"`
	Parent    uint32 `json:"parent,omitempty"`
	Order     int32  `json:"order,omitempty"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	DateAdded string `json:"dateAdded"` // ISO 8601 format
	IsFolder  bool   `json:"isFolder,omitempty"`
	Tags      string `json:"tags,omitempty"`
}

// BookmarkResponse represents the response structure for bookmark operations
type BookmarkResponse struct {
	Success   bool       `json:"success"`
	Bookmarks []Bookmark `json:"bookmarks"`
	Error     string     `json:"error,omitempty"`
}

// Certificate represents a client certificate for Gemini authentication
type Certificate struct {
	Subject     string `json:"subject"`
	Issuer      string `json:"issuer"`
	NotBefore   string `json:"notBefore"`         // ISO 8601 format
	NotAfter    string `json:"notAfter"`          // ISO 8601 format
	Fingerprint string `json:"fingerprint"`       // SHA-256 fingerprint (used as unique identifier)
	CertPEM     string `json:"certPEM,omitempty"` // PEM encoded certificate
	KeyPEM      string `json:"keyPEM,omitempty"`  // PEM encoded private key
}

// CertificateResponse represents the response structure for certificate operations
type CertificateResponse struct {
	Success      bool              `json:"success"`
	Certificates []Certificate     `json:"certificates"`
	Associations map[string]string `json:"associations"` // Removed omitempty to ensure empty maps are sent
	Error        string            `json:"error,omitempty"`
}

// InputRequest represents a request for user input from the frontend
type InputRequest struct {
	Prompt    string `json:"prompt"`
	Sensitive bool   `json:"sensitive"`
	URL       string `json:"url"`
}

// CertificateSelectRequest represents a request for certificate selection from the frontend
type CertificateSelectRequest struct {
	Prompt       string        `json:"prompt"`
	Meta         string        `json:"meta"`
	URL          string        `json:"url"`
	Certificates []Certificate `json:"certificates,omitempty"`
}

// Settings represents the application settings
type Settings struct {
	Padding      int        `json:"padding"`
	TextSize     int        `json:"textSize"`
	Homepage     string     `json:"homepage,omitempty"`
	Bookmarks    []Bookmark `json:"bookmarks"`
	BypassedURLs []string   `json:"bypassedUrls,omitempty"`
	ProxyURL     string     `json:"proxyUrl"`
	ProxyPort    int        `json:"proxyPort"`
	SyncEnabled  bool       `json:"syncEnabled,omitempty"`
	SyncServer   string     `json:"syncServer,omitempty"`
}

// SettingsResponse represents the response structure for settings operations
type SettingsResponse struct {
	Success  bool     `json:"success"`
	Settings Settings `json:"settings,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// CertificateSelectResponse represents the response with selected certificate fingerprint from frontend
type CertificateSelectResponse struct {
	URL           string `json:"url"`
	CertificateId string `json:"certificateId"` // This now contains the certificate fingerprint
}

// GenerateCertificateRequest represents the request structure for generating a certificate
type GenerateCertificateRequest struct {
	CommonName string `json:"commonName"`
}

// AppLoadBackend interface for handling messages
type AppLoadBackend interface {
	HandleMessage(replier *BackendReplier, message Message)
}

// BackendReplier handles sending messages back to the frontend
type BackendReplier struct {
	fd     int
	mutex  sync.Mutex // frames messages from concurrent fetches must not interleave
	locked bool
}

// CertificateManager handles certificate operations
type CertificateManager struct {
	certDir       string
	assocFilePath string
	mutex         sync.RWMutex
}

// AppLoad manages the connection and communication with AppLoad
type AppLoad struct {
	fd      int
	backend AppLoadBackend
}

// NewAppLoad creates a new AppLoad connection
func NewAppLoad(socketPath string, backend AppLoadBackend) (*AppLoad, error) {
	// Create Unix socket with SOCK_SEQPACKET
	fd, err := syscall.Socket(syscall.AF_UNIX, syscall.SOCK_SEQPACKET, 0)
	if err != nil {
		return nil, fmt.Errorf("failed to create socket: %v", err)
	}

	// Connect to the socket
	addr := &syscall.SockaddrUnix{Name: socketPath}
	err = syscall.Connect(fd, addr)
	if err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("failed to connect to socket: %v", err)
	}

	return &AppLoad{
		fd:      fd,
		backend: backend,
	}, nil
}

// Close closes the AppLoad connection
func (app *AppLoad) Close() error {
	return syscall.Close(app.fd)
}

// CreateReplier creates a new BackendReplier for sending messages
func (app *AppLoad) CreateReplier() *BackendReplier {
	return &BackendReplier{
		fd:     app.fd,
		locked: false,
	}
}

// Run starts the message processing loop
func (app *AppLoad) Run() error {
	replier := app.CreateReplier()

	for {
		// Read message header (8 bytes)
		headerBytes := make([]byte, 8)
		n, err := syscall.Read(app.fd, headerBytes)
		if err != nil {
			break
		}

		if n == 0 {
			break
		}

		if n < 8 {
			continue
		}

		// Parse header (little-endian)
		msgType := binary.LittleEndian.Uint32(headerBytes[0:4])
		length := binary.LittleEndian.Uint32(headerBytes[4:8])

		// Check if message size is within limits
		if length > MAX_PACKAGE_SIZE {
			return fmt.Errorf("message exceeds protocol spec")
		}

		// Read message content
		var content string
		if length > 0 {
			buffer := make([]byte, length)
			n, err := syscall.Read(app.fd, buffer)
			if err != nil {
				return fmt.Errorf("failed to read message content: %v", err)
			}

			if uint32(n) < length {
				continue
			}

			content = string(buffer)
		}

		// Handle the message
		message := Message{
			MsgType: msgType,
			Content: content,
		}

		app.backend.HandleMessage(replier, message)
	}

	// Send terminate message when connection closes
	terminateMsg := Message{
		MsgType: MSG_SYSTEM_TERMINATE,
		Content: "",
	}
	app.backend.HandleMessage(replier, terminateMsg)

	return nil
}

// SendMessage sends a message to the frontend
func (replier *BackendReplier) SendMessage(msgType uint32, content string) error {
	replier.mutex.Lock()
	defer replier.mutex.Unlock()

	if replier.locked {
		return fmt.Errorf("cannot send message to terminating frontend")
	}
	if len(content) > MAX_PACKAGE_SIZE {
		return fmt.Errorf("message too large for AppLoad protocol: %d bytes", len(content))
	}

	// Create header (little-endian)
	headerBytes := make([]byte, 8)
	binary.LittleEndian.PutUint32(headerBytes[0:4], msgType)
	binary.LittleEndian.PutUint32(headerBytes[4:8], uint32(len(content)))

	// Send header
	_, err := syscall.Write(replier.fd, headerBytes)
	if err != nil {
		return fmt.Errorf("failed to send header: %v", err)
	}

	// Send content if any
	if len(content) > 0 {
		_, err = syscall.Write(replier.fd, []byte(content))
		if err != nil {
			return fmt.Errorf("failed to send content: %v", err)
		}
	}

	return nil
}

// moveLegacyUserFile relocates a user data file that older versions stored
// directly in the home directory into the application's config directory
// (~/.config/irilon). It is a no-op when there is nothing to migrate or when
// the new location already holds data.
func moveLegacyUserFile(homeDir, configDir, legacyName, fileName string) error {
	legacyPath := filepath.Join(homeDir, legacyName)
	if _, err := os.Stat(legacyPath); err != nil {
		return nil // No legacy file; nothing to migrate.
	}
	newPath := filepath.Join(configDir, fileName)
	if _, err := os.Stat(newPath); err == nil {
		return nil // The new location already has data.
	}
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return err
	}
	if err := os.Rename(legacyPath, newPath); err != nil {
		return err
	}
	// The legacy files were created world-readable; certificates hold a private
	// key, so tighten both files now that they sit in the private config dir.
	return os.Chmod(newPath, 0600)
}

// userConfigPaths returns the user's home directory and the app's config
// directory ($XDG_CONFIG_HOME/irilon, or ~/.config/irilon when unset). Older
// versions stored the settings and certificates files directly in the home
// directory, where they cluttered it alongside xochitl's own files.
func userConfigPaths() (homeDir, configDir string, err error) {
	homeDir, err = os.UserHomeDir()
	if err != nil {
		return "", "", fmt.Errorf("failed to get user home directory: %v", err)
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", "", fmt.Errorf("failed to get user config directory: %v", err)
	}
	return homeDir, filepath.Join(base, "irilon"), nil
}

// logError writes a diagnostic line to stderr (captured by xochitl's / AppLoad's log).
func logError(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, "irilon: "+format+"\n", args...)
}

// writeFileAtomic writes data to path through a temp file in the same
// directory and a rename, so a crash or power loss can never leave a
// half-written config file behind.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	// Best-effort directory sync so the rename itself is durable.
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// backupCorruptFile moves a file that cannot be parsed out of the way so a
// fresh default can be written while keeping the bad copy for inspection.
func backupCorruptFile(path string) {
	backup := fmt.Sprintf("%s.corrupt-%s", path, time.Now().UTC().Format("20060102T150405Z"))
	os.Rename(path, backup)
}

// KnownHosts stores the first-seen certificate fingerprint per Gemini host
// (trust on first use). Gemini has no CA system: a host that later presents a
// different certificate is an error the user has to confirm.
type KnownHosts struct {
	path  string
	mutex sync.Mutex
}

type knownHostsError struct {
	Host      string
	Stored    string
	Presented string
}

func (e *knownHostsError) Error() string {
	return fmt.Sprintf("certificate for %s has changed (stored %s, presented %s)", e.Host, e.Stored, e.Presented)
}

func NewKnownHosts(path string) *KnownHosts {
	return &KnownHosts{path: path}
}

func (kh *KnownHosts) load() map[string]string {
	hosts := make(map[string]string)
	data, err := os.ReadFile(kh.path)
	if err != nil {
		return hosts
	}
	if err := json.Unmarshal(data, &hosts); err != nil {
		return make(map[string]string)
	}
	if hosts == nil {
		hosts = make(map[string]string)
	}
	return hosts
}

func (kh *KnownHosts) save(hosts map[string]string) error {
	data, err := json.MarshalIndent(hosts, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(kh.path), 0700); err != nil {
		return err
	}
	return writeFileAtomic(kh.path, data, 0600)
}

// Get returns the stored fingerprint for host, or "" when none is pinned.
func (kh *KnownHosts) Get(host string) (string, error) {
	if host == "" {
		return "", fmt.Errorf("missing host")
	}
	kh.mutex.Lock()
	defer kh.mutex.Unlock()
	hosts := kh.load()
	return hosts[host], nil
}

// Check verifies the presented fingerprint for host. The first fingerprint
// seen for a host is recorded; a different one returns *knownHostsError.
func (kh *KnownHosts) Check(host, fingerprint string) error {
	if host == "" || fingerprint == "" {
		return fmt.Errorf("missing host or certificate fingerprint")
	}
	kh.mutex.Lock()
	defer kh.mutex.Unlock()
	hosts := kh.load()
	if stored, ok := hosts[host]; ok {
		if stored == fingerprint {
			return nil
		}
		return &knownHostsError{Host: host, Stored: stored, Presented: fingerprint}
	}
	hosts[host] = fingerprint
	if err := kh.save(hosts); err != nil {
		return fmt.Errorf("failed to record certificate for %s: %v", host, err)
	}
	return nil
}

// Trust records fingerprint as the accepted (or replacement) certificate for
// host, e.g. after the user confirmed a changed certificate.
func (kh *KnownHosts) Trust(host, fingerprint string) error {
	if host == "" || fingerprint == "" {
		return fmt.Errorf("missing host or certificate fingerprint")
	}
	kh.mutex.Lock()
	defer kh.mutex.Unlock()
	hosts := kh.load()
	hosts[host] = fingerprint
	if err := kh.save(hosts); err != nil {
		return fmt.Errorf("failed to save certificate for %s: %v", host, err)
	}
	return nil
}

// List returns a copy of the pinned host -> fingerprint map.
func (kh *KnownHosts) List() map[string]string {
	if kh == nil {
		return map[string]string{}
	}
	kh.mutex.Lock()
	defer kh.mutex.Unlock()
	return kh.load()
}

// Remove forgets the pinned fingerprint for host (the next visit records a
// fresh one).
func (kh *KnownHosts) Remove(host string) error {
	if kh == nil || host == "" {
		return nil
	}
	kh.mutex.Lock()
	defer kh.mutex.Unlock()
	hosts := kh.load()
	if _, ok := hosts[host]; !ok {
		return nil
	}
	delete(hosts, host)
	return kh.save(hosts)
}

// writeEmptyCertificates writes a fresh certificate store to path.
func writeEmptyCertificates(path string) error {
	certificates := struct {
		Certificates []Certificate     `json:"certificates"`
		Associations map[string]string `json:"associations"` // domain -> cert fingerprint
	}{
		Certificates: []Certificate{},
		Associations: make(map[string]string),
	}
	data, err := json.MarshalIndent(certificates, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to create initial certificates file: %v", err)
	}
	if err := writeFileAtomic(path, data, 0600); err != nil {
		return fmt.Errorf("failed to write initial certificates file: %v", err)
	}
	return nil
}

// validateCertificatesFile reports whether path parses as a certificate store.
func validateCertificatesFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var certData struct {
		Certificates []Certificate     `json:"certificates"`
		Associations map[string]string `json:"associations"`
	}
	return json.Unmarshal(data, &certData)
}

// NewCertificateManager creates a new certificate manager
func NewCertificateManager() (*CertificateManager, error) {
	homeDir, configDir, err := userConfigPaths()
	if err != nil {
		return nil, err
	}

	if err := moveLegacyUserFile(homeDir, configDir, ".gemini-certificates.json", "certificates.json"); err != nil {
		return nil, fmt.Errorf("failed to migrate certificates file: %v", err)
	}
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create config directory: %v", err)
	}

	// Path for certificates file
	certFilePath := filepath.Join(configDir, "certificates.json")

	// Create certificates file if it doesn't exist
	if _, err := os.Stat(certFilePath); os.IsNotExist(err) {
		if err := writeEmptyCertificates(certFilePath); err != nil {
			return nil, err
		}
	} else {
		// A corrupt file (e.g. from an interrupted write in an older version)
		// used to brick every certificate operation; keep a copy and start fresh.
		if err := validateCertificatesFile(certFilePath); err != nil {
			backupCorruptFile(certFilePath)
			if err := writeEmptyCertificates(certFilePath); err != nil {
				return nil, err
			}
		}
	}

	return &CertificateManager{
		certDir:       configDir,
		assocFilePath: certFilePath, // Use the same file for both certificates and associations
	}, nil
}

// ListCertificates returns all certificates
func (cm *CertificateManager) ListCertificates() ([]Certificate, error) {
	cm.mutex.RLock()
	defer cm.mutex.RUnlock()

	// Read certificates from JSON file
	data, err := os.ReadFile(cm.assocFilePath) // This file now contains both certificates and associations
	if err != nil {
		return nil, fmt.Errorf("failed to read certificates file: %v", err)
	}

	var certData struct {
		Certificates []Certificate     `json:"certificates"`
		Associations map[string]string `json:"associations"` // domain -> cert fingerprint
	}

	if err := json.Unmarshal(data, &certData); err != nil {
		return nil, fmt.Errorf("failed to parse certificates file: %v", err)
	}

	return certData.Certificates, nil
}

// GetCertificateForDomain returns the certificate fingerprint associated with a domain
func (cm *CertificateManager) GetCertificateForDomain(domain string) (string, error) {
	cm.mutex.RLock()
	defer cm.mutex.RUnlock()

	// Read associations file
	data, err := os.ReadFile(cm.assocFilePath)
	if err != nil {
		return "", fmt.Errorf("failed to read associations file: %v", err)
	}

	var associations struct {
		Associations map[string]string `json:"associations"` // domain -> cert fingerprint
	}

	if err := json.Unmarshal(data, &associations); err != nil {
		return "", fmt.Errorf("failed to parse associations file: %v", err)
	}

	certId, exists := associations.Associations[domain]
	if !exists {
		return "", fmt.Errorf("no certificate associated with domain: %s", domain)
	}

	return certId, nil
}

// SetCertificateForDomain associates a certificate fingerprint with a domain
func (cm *CertificateManager) SetCertificateForDomain(domain, certId string) error {
	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	// Read existing certificates and associations
	data, err := os.ReadFile(cm.assocFilePath)
	if err != nil {
		return fmt.Errorf("failed to read certificates file: %v", err)
	}

	var certData struct {
		Certificates []Certificate     `json:"certificates"`
		Associations map[string]string `json:"associations"` // domain -> cert fingerprint
	}

	if err := json.Unmarshal(data, &certData); err != nil {
		return fmt.Errorf("failed to parse certificates file: %v", err)
	}

	// Initialize associations map if nil
	if certData.Associations == nil {
		certData.Associations = make(map[string]string)
	}

	// Set the association
	certData.Associations[domain] = certId

	// Save updated certificates and associations
	newData, err := json.MarshalIndent(certData, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal certificates data: %v", err)
	}

	if err := writeFileAtomic(cm.assocFilePath, newData, 0600); err != nil {
		return fmt.Errorf("failed to write certificates file: %v", err)
	}

	return nil
}

// loadCertificateByFingerprint loads a certificate by its fingerprint from the JSON file
func (b *GeminiBackend) loadCertificateByFingerprint(fingerprint string) (tls.Certificate, error) {
	certificates, err := b.certificateManager.ListCertificates()
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("failed to list certificates: %v", err)
	}

	// Find the certificate with the matching fingerprint
	var certData *Certificate
	for _, cert := range certificates {
		if cert.Fingerprint == fingerprint {
			certData = &cert
			break
		}
	}

	if certData == nil {
		return tls.Certificate{}, fmt.Errorf("certificate not found: %s", fingerprint)
	}

	// Parse the PEM data
	certBlock, _ := pem.Decode([]byte(certData.CertPEM))
	if certBlock == nil {
		return tls.Certificate{}, fmt.Errorf("failed to decode certificate PEM")
	}

	keyBlock, _ := pem.Decode([]byte(certData.KeyPEM))
	if keyBlock == nil {
		return tls.Certificate{}, fmt.Errorf("failed to decode key PEM")
	}

	// Parse the certificate and key
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("failed to parse certificate: %v", err)
	}

	key, err := x509.ParsePKCS8PrivateKey(keyBlock.Bytes)
	if err != nil {
		return tls.Certificate{}, fmt.Errorf("failed to parse key: %v", err)
	}

	// Create TLS certificate
	tlsCert := tls.Certificate{
		Certificate: [][]byte{cert.Raw},
		PrivateKey:  key,
		Leaf:        cert,
	}

	return tlsCert, nil
}

// ListAssociations returns all domain-to-certificate associations
func (cm *CertificateManager) ListAssociations() (map[string]string, error) {
	cm.mutex.RLock()
	defer cm.mutex.RUnlock()

	// Read associations file
	data, err := os.ReadFile(cm.assocFilePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read associations file: %v", err)
	}

	var associations struct {
		Associations map[string]string `json:"associations"` // domain -> cert fingerprint
	}

	if err := json.Unmarshal(data, &associations); err != nil {
		return nil, fmt.Errorf("failed to parse associations file: %v", err)
	}

	// Return a copy of the associations map
	result := make(map[string]string)
	for domain, certId := range associations.Associations {
		result[domain] = certId
	}

	return result, nil
}

// GenerateCertificate creates a new self-signed certificate
func (cm *CertificateManager) GenerateCertificate(commonName string) (Certificate, error) {
	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	// Generate an ECDSA P-256 key: instant on tablet CPUs (RSA-2048 takes
	// seconds there) and standard for Gemini client certificates.
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return Certificate{}, fmt.Errorf("failed to generate private key: %v", err)
	}

	// Create certificate template
	notBefore := time.Now()
	notAfter := notBefore.Add(365 * 24 * time.Hour) // 1 year validity

	serialNumber, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return Certificate{}, fmt.Errorf("failed to generate serial number: %v", err)
	}

	template := x509.Certificate{
		SerialNumber: serialNumber,
		Subject: pkix.Name{
			CommonName:   commonName,
			Organization: []string{"Irilon Browser"},
		},
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
	}

	// Create certificate
	certBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)
	if err != nil {
		return Certificate{}, fmt.Errorf("failed to create certificate: %v", err)
	}

	// Parse certificate for information
	cert, err := x509.ParseCertificate(certBytes)
	if err != nil {
		return Certificate{}, fmt.Errorf("failed to parse certificate: %v", err)
	}

	// Encode certificate and key as PEM strings for storage in JSON
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certBytes})
	privBytes, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		return Certificate{}, fmt.Errorf("failed to marshal private key: %v", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privBytes})

	// Calculate fingerprint (used as unique identifier)
	fingerprint := sha256.Sum256(cert.Raw)
	fingerprintStr := fmt.Sprintf("%x", fingerprint)

	// Create certificate object with PEM data
	certificate := Certificate{
		Subject:     cert.Subject.String(),
		Issuer:      cert.Issuer.String(),
		NotBefore:   cert.NotBefore.Format(time.RFC3339),
		NotAfter:    cert.NotAfter.Format(time.RFC3339),
		Fingerprint: fingerprintStr,
		CertPEM:     string(certPEM),
		KeyPEM:      string(keyPEM),
	}

	// Load existing certificates and associations
	data, err := os.ReadFile(cm.assocFilePath)
	if err != nil {
		return Certificate{}, fmt.Errorf("failed to read certificates file: %v", err)
	}

	var certData struct {
		Certificates []Certificate     `json:"certificates"`
		Associations map[string]string `json:"associations"` // domain -> cert fingerprint
	}

	if err := json.Unmarshal(data, &certData); err != nil {
		return Certificate{}, fmt.Errorf("failed to parse certificates file: %v", err)
	}

	// Add new certificate to the list
	certData.Certificates = append(certData.Certificates, certificate)

	// Save updated data
	newData, err := json.MarshalIndent(certData, "", "  ")
	if err != nil {
		return Certificate{}, fmt.Errorf("failed to marshal certificates data: %v", err)
	}

	if err := writeFileAtomic(cm.assocFilePath, newData, 0600); err != nil {
		return Certificate{}, fmt.Errorf("failed to write certificates file: %v", err)
	}

	return certificate, nil
}

// RemoveCertificate removes a certificate by its fingerprint
func (cm *CertificateManager) RemoveCertificate(fingerprint string) error {
	cm.mutex.Lock()
	defer cm.mutex.Unlock()

	// Read existing certificates and associations
	data, err := os.ReadFile(cm.assocFilePath)
	if err != nil {
		return fmt.Errorf("failed to read certificates file: %v", err)
	}

	var certData struct {
		Certificates []Certificate     `json:"certificates"`
		Associations map[string]string `json:"associations"` // domain -> cert fingerprint
	}

	if err := json.Unmarshal(data, &certData); err != nil {
		return fmt.Errorf("failed to parse certificates file: %v", err)
	}

	// Remove the certificate with the matching fingerprint
	found := false
	newCertificates := make([]Certificate, 0, len(certData.Certificates))
	for _, cert := range certData.Certificates {
		if cert.Fingerprint == fingerprint {
			found = true
			// Don't add this certificate to the new list
		} else {
			newCertificates = append(newCertificates, cert)
		}
	}

	if !found {
		return fmt.Errorf("certificate not found: %s", fingerprint)
	}

	certData.Certificates = newCertificates

	// Also remove any associations that reference this certificate
	removedAssociations := 0
	for domain, certFingerprint := range certData.Associations {
		if certFingerprint == fingerprint {
			delete(certData.Associations, domain)
			removedAssociations++
		}
	}

	// Save updated certificates and associations
	newData, err := json.MarshalIndent(certData, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal certificates data: %v", err)
	}

	if err := writeFileAtomic(cm.assocFilePath, newData, 0600); err != nil {
		return fmt.Errorf("failed to write certificates file: %v", err)
	}

	return nil
}

// GeminiResponse represents the response structure sent to the frontend
type GeminiResponse struct {
	Success   bool   `json:"success"`
	URL       string `json:"url"`
	Content   string `json:"content,omitempty"`
	PlainText bool   `json:"plainText,omitempty"`
	Error     string `json:"error,omitempty"`
}

// SettingsManager handles application settings
type SettingsManager struct {
	settingsFile string
	mutex        sync.RWMutex
}

// getDefaultBookmarks returns the default bookmarks embedded in the application
func getDefaultBookmarks() []Bookmark {
	return []Bookmark{
		{
			Title:     "🌒 BBS",
			URL:       "gemini://bbs.geminispace.org",
			DateAdded: "2026-02-01T23:25:31Z",
		},
		{
			Title:     "Cosmos",
			URL:       "gemini://skyjake.fi/~Cosmos/",
			DateAdded: "2026-02-07T19:25:48Z",
		},
		{
			Title:     "Antenna",
			URL:       "gemini://antenna.michaelnordmeyer.com/",
			DateAdded: "2026-02-07T19:25:48Z",
		},
		{
			Title:     "Smol.Pub",
			URL:       "gemini://smol.pub",
			DateAdded: "2026-02-07T19:25:48Z",
		},
		{
			Title:     "Station",
			URL:       "gemini://station.martinrue.com",
			DateAdded: "2026-02-07T19:25:48Z",
		},
		{
			Title:     "Newswaffle",
			URL:       "gemini://gemi.dev/cgi-bin/waffle.cgi",
			DateAdded: "2026-02-07T19:25:48Z",
		},
		{
			Title:     "CAPCOM",
			URL:       "gemini://gemini.circumlunar.space/capcom/",
			DateAdded: "2026-02-07T19:25:48Z",
		},
		{
			Title:     "Kennedy Search Engine",
			URL:       "gemini://kennedy.gemi.dev",
			DateAdded: "2026-02-07T19:25:48Z",
		},
	}
}

// NewSettingsManager creates a new settings manager
func NewSettingsManager() (*SettingsManager, error) {
	homeDir, configDir, err := userConfigPaths()
	if err != nil {
		return nil, err
	}

	if err := moveLegacyUserFile(homeDir, configDir, ".irilon-settings.json", "settings.json"); err != nil {
		return nil, fmt.Errorf("failed to migrate settings file: %v", err)
	}
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create config directory: %v", err)
	}

	settingsFile := filepath.Join(configDir, "settings.json")

	if _, err := os.Stat(settingsFile); os.IsNotExist(err) {
		if err := writeDefaultSettings(settingsFile); err != nil {
			return nil, err
		}
	} else if err := validateSettingsFile(settingsFile); err != nil {
		// A corrupt settings file used to brick the app (no homepage, every
		// save failing); keep the bad copy and start from defaults.
		backupCorruptFile(settingsFile)
		if err := writeDefaultSettings(settingsFile); err != nil {
			return nil, err
		}
	}

	return &SettingsManager{
		settingsFile: settingsFile,
	}, nil
}

// writeDefaultSettings writes the initial settings file (with the default
// bookmarks and homepage).
func writeDefaultSettings(path string) error {
	settings := Settings{
		Padding:      50,
		TextSize:     18,
		Homepage:     "gemini://geminiprotocol.net/",
		Bookmarks:    getDefaultBookmarks(),
		BypassedURLs: []string{},
		ProxyURL:     "",
		ProxyPort:    0,
	}
	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to create initial settings file: %v", err)
	}
	if err := writeFileAtomic(path, data, 0600); err != nil {
		return fmt.Errorf("failed to write initial settings file: %v", err)
	}
	return nil
}

// validateSettingsFile reports whether path parses as a settings file.
func validateSettingsFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var settings Settings
	return json.Unmarshal(data, &settings)
}

// LoadSettings loads settings from the JSON file
func (sm *SettingsManager) LoadSettings() (Settings, error) {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()

	data, err := os.ReadFile(sm.settingsFile)
	if err != nil {
		return Settings{}, fmt.Errorf("failed to read settings file: %v", err)
	}

	var settings Settings
	if err := json.Unmarshal(data, &settings); err != nil {
		return Settings{}, fmt.Errorf("failed to parse settings file: %v", err)
	}

	return settings, nil
}

// SaveSettings saves settings to the JSON file
func (sm *SettingsManager) SaveSettings(settings Settings) error {
	sm.mutex.Lock()
	defer sm.mutex.Unlock()

	data, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal settings: %v", err)
	}

	if err := writeFileAtomic(sm.settingsFile, data, 0600); err != nil {
		return fmt.Errorf("failed to write settings file: %v", err)
	}

	return nil
}

// GeminiBackend handles Gemini protocol requests
type GeminiBackend struct {
	certificateManager *CertificateManager
	settingsManager    *SettingsManager
	knownHosts         *KnownHosts
	pageCache          *PageCache
	session            *SessionStore
	bookmarkStore      *BookmarkStore
	syncManager        *SyncManager
	feeds              *FeedManager
	autoSyncStarted    atomic.Bool
	bypassedURLs       map[string]bool // Hosts that have bypassed certificate validation
	bypassedURLsMutex  sync.RWMutex    // Mutex to protect bypassedURLs map
	// requestSeq identifies the latest navigation request: fetches run in
	// goroutines and a superseded one drops its response instead of the
	// frontend showing a stale page.
	requestSeq atomic.Uint64
}

// stale reports whether gen is no longer the latest navigation request.
func (b *GeminiBackend) stale(gen uint64) bool {
	return gen != b.requestSeq.Load()
}

// publicCertificates returns copies of certs without the PEM certificate and
// private key data, for sending to the frontend (which only shows metadata).
func publicCertificates(certs []Certificate) []Certificate {
	out := make([]Certificate, len(certs))
	for i, cert := range certs {
		cert.CertPEM = ""
		cert.KeyPEM = ""
		out[i] = cert
	}
	return out
}

// HandleMessage processes messages from the QML frontend
func (b *GeminiBackend) HandleMessage(replier *BackendReplier, message Message) {
	switch message.MsgType {
	case MSG_SYSTEM_NEW_COORDINATOR:
		// A frontend connected (or reconnected): push the current settings so
		// the frontend does not depend on its own first request winning the
		// race against the backend connecting to AppLoad.
		b.handleGetSettings(replier)
		b.maybeAutoSync(replier)
	case MSG_SYSTEM_TERMINATE:
		// Frontend terminating - no logging needed
	case GEMINI_REQUEST:
		gen := b.requestSeq.Add(1)
		go b.handlePageRequest(replier, message.Content, gen, false)
	case GEMINI_REQUEST_CACHED:
		gen := b.requestSeq.Add(1)
		go b.handlePageRequest(replier, message.Content, gen, true)
	case INLINE_IMAGE_REQUEST:
		// Inline images are requested beside the current page; do not bump the
		// generation (that would cancel an in-flight page navigation).
		gen := b.requestSeq.Load()
		go b.fetchGeminiPageWithRedirectCount(replier, message.Content, 0, gen)
	case BOOKMARK_ADD:
		b.handleAddBookmark(replier, message.Content)
	case BOOKMARK_REMOVE:
		b.handleRemoveBookmark(replier, message.Content)
	case BOOKMARK_LIST:
		b.handleListBookmarks(replier)
	case BOOKMARK_UPDATE:
		b.handleUpdateBookmark(replier, message.Content)
	case BOOKMARK_ADD_FOLDER:
		b.handleAddFolderBookmark(replier, message.Content)
	case BOOKMARK_SUBSCRIBE:
		b.handleSubscribeBookmark(replier, message.Content)
	case BOOKMARK_UNSUBSCRIBE:
		b.handleUnsubscribeBookmark(replier, message.Content)
	case CERTIFICATE_LIST:
		b.handleListCertificates(replier)
	case CERTIFICATE_GENERATE:
		b.handleGenerateCertificate(replier, message.Content)
	case CERTIFICATE_LIST_ASSOCIATIONS:
		b.handleListCertificateAssociations(replier)
	case CERTIFICATE_REMOVE:
		b.handleRemoveCertificate(replier, message.Content)
	case CERTIFICATE_DISASSOCIATE:
		b.handleDisassociateDomain(replier, message.Content)
	case CERTIFICATE_SELECT_RESPONSE:
		b.handleCertificateSelectResponse(replier, message.Content)
	case CERTIFICATE_BYPASS:
		b.addBypassedURL(message.Content)
	case CERTIFICATE_TRUST_NEW:
		b.handleCertificateTrust(replier, message.Content)
	case INPUT_RESPONSE:
		// The user answered an input prompt (status 10/11). Re-issue the
		// original request with the input appended as a query string.
		b.handleInputResponse(replier, message.Content)
	case INPUT_CANCEL:
		// The user dismissed an input prompt; abort the pending request.
	case SETTINGS_GET:
		b.handleGetSettings(replier)
	case SETTINGS_SAVE:
		b.handleSaveSettings(replier, message.Content)
	case KNOWN_HOSTS_LIST:
		b.handleListKnownHosts(replier)
	case KNOWN_HOST_FORGET:
		b.handleForgetKnownHost(replier, message.Content)
	case BYPASS_REMOVE:
		b.handleRemoveBypass(replier, message.Content)
	case PAGE_INFO_GET:
		b.handlePageInfo(replier, message.Content)
	case SESSION_GET:
		b.handleGetSession(replier)
	case SESSION_SAVE:
		b.handleSaveSession(message.Content)
	case SYNC_STATUS_GET:
		b.handleSyncStatus(replier)
	case SYNC_NOW:
		go b.handleSyncNow(replier)
	case SYNC_TRUST_SERVER:
		go b.handleSyncTrust(replier)
	case FEEDS_GET:
		b.handleFeedsGet(replier)
	case FEEDS_REFRESH:
		go b.handleFeedsRefresh(replier)
	case FEED_ENTRIES_GET:
		b.handleFeedEntriesGet(replier, message.Content)
	case FEED_MARK_READ:
		b.handleFeedMarkRead(replier, message.Content)
	case FEED_ENTRY_GET:
		go b.handleFeedEntryGet(replier, message.Content)
	}
}

// handleAddBookmark adds a local bookmark to bookmarks.json.
func (b *GeminiBackend) handleAddBookmark(replier *BackendReplier, content string) {
	var bookmarkData struct {
		Title string `json:"title"`
		URL   string `json:"url"`
	}
	if err := json.Unmarshal([]byte(content), &bookmarkData); err != nil {
		b.sendBookmarkResponse(replier, BookmarkResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to parse bookmark data: %v", err),
		})
		return
	}
	bookmarks, err := b.bookmarkStore.Add(bookmarkData.Title, bookmarkData.URL)
	if err != nil {
		current, _ := b.bookmarkStore.List()
		b.sendBookmarkResponse(replier, BookmarkResponse{
			Success:   false,
			Bookmarks: current,
			Error:     err.Error(),
		})
		return
	}
	b.sendBookmarkResponse(replier, BookmarkResponse{Success: true, Bookmarks: bookmarks})
}

// handleRemoveBookmark removes a bookmark by URL, or by numeric ID when the
// frontend sends {"id": N} (used for folders, which have no URL).
func (b *GeminiBackend) handleRemoveBookmark(replier *BackendReplier, content string) {
	trimmed := strings.TrimSpace(content)
	var bookmarks []Bookmark
	var err error
	if strings.HasPrefix(trimmed, "{") {
		var req struct {
			ID  uint32 `json:"id"`
			URL string `json:"url"`
		}
		if jErr := json.Unmarshal([]byte(trimmed), &req); jErr != nil {
			b.sendBookmarkResponse(replier, BookmarkResponse{
				Success: false,
				Error:   "Invalid bookmark reference",
			})
			return
		}
		if req.ID > 0 {
			bookmarks, err = b.bookmarkStore.RemoveByID(req.ID)
		} else if req.URL != "" {
			bookmarks, err = b.bookmarkStore.RemoveByURL(req.URL)
		} else {
			err = fmt.Errorf("bookmark ID or URL is required")
		}
	} else if trimmed == "" {
		err = fmt.Errorf("URL parameter is required")
	} else {
		bookmarks, err = b.bookmarkStore.RemoveByURL(trimmed)
	}
	if err != nil {
		b.sendBookmarkResponse(replier, BookmarkResponse{
			Success: false,
			Error:   err.Error(),
		})
		return
	}
	b.sendBookmarkResponse(replier, BookmarkResponse{Success: true, Bookmarks: bookmarks})
}

// handleUpdateBookmark changes a bookmark's title and/or moves it to another
// folder (parent 0 = top level).
func (b *GeminiBackend) handleUpdateBookmark(replier *BackendReplier, content string) {
	var req struct {
		ID     uint32 `json:"id"`
		Title  string `json:"title"`
		Parent uint32 `json:"parent"`
	}
	if err := json.Unmarshal([]byte(content), &req); err != nil {
		b.sendBookmarkResponse(replier, BookmarkResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to parse bookmark edit: %v", err),
		})
		return
	}
	bookmarks, err := b.bookmarkStore.Update(req.ID, req.Title, req.Parent)
	if err != nil {
		b.sendBookmarkResponse(replier, BookmarkResponse{
			Success: false,
			Error:   err.Error(),
		})
		return
	}
	b.sendBookmarkResponse(replier, BookmarkResponse{Success: true, Bookmarks: bookmarks})
}

// handleAddFolderBookmark creates a new folder (optionally inside another
// folder) and replies with the updated bookmark list.
func (b *GeminiBackend) handleAddFolderBookmark(replier *BackendReplier, content string) {
	var req struct {
		Title  string `json:"title"`
		Parent uint32 `json:"parent"`
	}
	if err := json.Unmarshal([]byte(content), &req); err != nil {
		b.sendBookmarkResponse(replier, BookmarkResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to parse folder request: %v", err),
		})
		return
	}
	bookmarks, err := b.bookmarkStore.AddFolder(req.Title, req.Parent)
	if err != nil {
		b.sendBookmarkResponse(replier, BookmarkResponse{
			Success: false,
			Error:   err.Error(),
		})
		return
	}
	b.sendBookmarkResponse(replier, BookmarkResponse{Success: true, Bookmarks: bookmarks})
}

// handleSubscribeBookmark tags a page as a Lagrange-style feed subscription.
// Request: {"url": "...", "title": "...", "type": "gemini|headings|tinylog",
// "ignoreWeb": false}
func (b *GeminiBackend) handleSubscribeBookmark(replier *BackendReplier, content string) {
	var req struct {
		URL       string `json:"url"`
		Title     string `json:"title"`
		Type      string `json:"type"`
		IgnoreWeb bool   `json:"ignoreWeb"`
	}
	if err := json.Unmarshal([]byte(content), &req); err != nil {
		b.sendBookmarkResponse(replier, BookmarkResponse{Success: false, Error: "invalid subscription request"})
		return
	}
	bookmarks, err := b.bookmarkStore.SetSubscription(req.URL, req.Title, req.Type, req.IgnoreWeb)
	if err != nil {
		b.sendBookmarkResponse(replier, BookmarkResponse{Success: false, Error: err.Error()})
		return
	}
	b.sendBookmarkResponse(replier, BookmarkResponse{Success: true, Bookmarks: bookmarks})
}

// handleUnsubscribeBookmark removes feed tags from a bookmark.
func (b *GeminiBackend) handleUnsubscribeBookmark(replier *BackendReplier, content string) {
	var req struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(content), &req); err != nil || strings.TrimSpace(req.URL) == "" {
		b.sendBookmarkResponse(replier, BookmarkResponse{Success: false, Error: "URL is required"})
		return
	}
	bookmarks, err := b.bookmarkStore.RemoveSubscription(strings.TrimSpace(req.URL))
	if err != nil {
		b.sendBookmarkResponse(replier, BookmarkResponse{Success: false, Error: err.Error()})
		return
	}
	b.sendBookmarkResponse(replier, BookmarkResponse{Success: true, Bookmarks: bookmarks})
}

// handleListBookmarks returns all bookmarks.
func (b *GeminiBackend) handleListBookmarks(replier *BackendReplier) {
	bookmarks, err := b.bookmarkStore.List()
	if err != nil {
		b.sendBookmarkResponse(replier, BookmarkResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to load bookmarks: %v", err),
		})
		return
	}
	b.sendBookmarkResponse(replier, BookmarkResponse{Success: true, Bookmarks: bookmarks})
}

// sendBookmarkResponse sends a bookmark response to the frontend
func (b *GeminiBackend) sendBookmarkResponse(replier *BackendReplier, response BookmarkResponse) {
	jsonResponse, err := json.Marshal(response)
	if err != nil {
		return
	}
	if err := replier.SendMessage(BOOKMARK_RESPONSE, string(jsonResponse)); err != nil {
		logError("%v", err)
	}
}

// handleListCertificates handles listing all certificates
func (b *GeminiBackend) handleListCertificates(replier *BackendReplier) {
	certificates, err := b.certificateManager.ListCertificates()
	if err != nil {
		response := CertificateResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to load certificates: %v", err),
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	response := CertificateResponse{
		Success:      true,
		Certificates: publicCertificates(certificates),
	}
	b.sendCertificateResponse(replier, response)
}

// handleGenerateCertificate handles generating a new certificate
func (b *GeminiBackend) handleGenerateCertificate(replier *BackendReplier, content string) {
	var req GenerateCertificateRequest
	if err := json.Unmarshal([]byte(content), &req); err != nil {
		response := CertificateResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to parse certificate request: %v", err),
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	if _, err := b.certificateManager.GenerateCertificate(req.CommonName); err != nil {
		response := CertificateResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to generate certificate: %v", err),
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	// After generating a certificate, send the complete list of certificates
	certificates, err := b.certificateManager.ListCertificates()
	if err != nil {
		response := CertificateResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to load certificates: %v", err),
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	response := CertificateResponse{
		Success:      true,
		Certificates: publicCertificates(certificates),
	}
	b.sendCertificateResponse(replier, response)
}

// handleRemoveCertificate handles removing a certificate
func (b *GeminiBackend) handleRemoveCertificate(replier *BackendReplier, content string) {
	// Content should be the fingerprint of the certificate to remove
	fingerprint := strings.TrimSpace(content)
	if fingerprint == "" {
		response := CertificateResponse{
			Success: false,
			Error:   "Empty fingerprint provided",
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	if err := b.certificateManager.RemoveCertificate(fingerprint); err != nil {
		response := CertificateResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to remove certificate: %v", err),
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	// After removing a certificate, send the updated list of certificates
	certificates, err := b.certificateManager.ListCertificates()
	if err != nil {
		response := CertificateResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to load certificates: %v", err),
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	// Also get updated associations
	associations, err := b.certificateManager.ListAssociations()
	if err != nil {
		response := CertificateResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to load associations: %v", err),
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	response := CertificateResponse{
		Success:      true,
		Certificates: publicCertificates(certificates),
	}
	b.sendCertificateResponse(replier, response)

	// Send updated associations as well
	assocResponse := struct {
		Success      bool              `json:"success"`
		Associations map[string]string `json:"associations"` // Removed omitempty to ensure empty maps are sent
		Error        string            `json:"error,omitempty"`
	}{
		Success:      true,
		Associations: associations,
	}

	jsonResponse, err := json.Marshal(assocResponse)
	if err != nil {
		return
	}

	err = replier.SendMessage(CERTIFICATE_ASSOCIATIONS, string(jsonResponse))
	if err != nil {
		logError("%v", err)
	}
}

// handleDisassociateDomain handles removing a domain-certificate association
func (b *GeminiBackend) handleDisassociateDomain(replier *BackendReplier, content string) {
	// Content should be the domain to disassociate
	domain := strings.TrimSpace(content)
	if domain == "" {
		response := CertificateResponse{
			Success: false,
			Error:   "Empty domain provided",
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	// Read existing associations
	data, err := os.ReadFile(b.certificateManager.assocFilePath)
	if err != nil {
		response := CertificateResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to read associations file: %v", err),
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	var certData struct {
		Certificates []Certificate     `json:"certificates"`
		Associations map[string]string `json:"associations"` // domain -> cert fingerprint
	}

	if err := json.Unmarshal(data, &certData); err != nil {
		response := CertificateResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to parse associations file: %v", err),
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	// Remove the association
	if _, exists := certData.Associations[domain]; exists {
		delete(certData.Associations, domain)
	} else {
		// This isn't really an error, just means there was no association
	}

	// Save updated associations
	newData, err := json.MarshalIndent(certData, "", "  ")
	if err != nil {
		response := CertificateResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to marshal associations data: %v", err),
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	if err := writeFileAtomic(b.certificateManager.assocFilePath, newData, 0600); err != nil {
		response := CertificateResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to write associations file: %v", err),
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	// Send updated associations list directly from the in-memory data
	// to avoid potential race conditions with file reading
	// Ensure we send an empty map rather than nil when there are no associations
	associationsToSend := certData.Associations
	if associationsToSend == nil {
		associationsToSend = make(map[string]string)
	}

	type AssociationsResponse struct {
		Success      bool              `json:"success"`
		Associations map[string]string `json:"associations,omitempty"`
		Error        string            `json:"error,omitempty"`
	}

	assocResponse := AssociationsResponse{
		Success:      true,
		Associations: associationsToSend,
	}

	jsonResponse, err := json.Marshal(assocResponse)
	if err != nil {
		return
	}

	err = replier.SendMessage(CERTIFICATE_SELECT_RESPONSE, string(jsonResponse))
	if err != nil {
		logError("%v", err)
	}
}

// handleCertificateSelectResponse handles the certificate selection response from frontend
func (b *GeminiBackend) handleCertificateSelectResponse(replier *BackendReplier, content string) {
	var resp CertificateSelectResponse
	if err := json.Unmarshal([]byte(content), &resp); err != nil {
		return
	}

	// Parse the URL to extract the domain
	parsedURL, err := url.Parse(resp.URL)
	if err != nil {
		return
	}

	domain := parsedURL.Hostname()

	// Store the certificate association
	if err := b.certificateManager.SetCertificateForDomain(domain, resp.CertificateId); err != nil {
		return
	}

	// Notify frontend that certificate association has been updated
	// Send message type 607 with the full associations list
	associations, err := b.certificateManager.ListAssociations()
	if err != nil {
		return
	}

	type AssociationsResponse struct {
		Success      bool              `json:"success"`
		Associations map[string]string `json:"associations,omitempty"`
		Error        string            `json:"error,omitempty"`
	}

	assocResponse := AssociationsResponse{
		Success:      true,
		Associations: associations,
	}

	jsonResponse, err := json.Marshal(assocResponse)
	if err != nil {
		return
	}

	err = replier.SendMessage(CERTIFICATE_SELECT_RESPONSE, string(jsonResponse))
	if err != nil {
		logError("%v", err)
	}
}

// sendCertificateResponse sends a certificate response to the frontend
func (b *GeminiBackend) sendCertificateResponse(replier *BackendReplier, response CertificateResponse) {
	jsonResponse, err := json.Marshal(response)
	if err != nil {
		return
	}

	err = replier.SendMessage(CERTIFICATE_RESPONSE, string(jsonResponse))
	if err != nil {
		logError("%v", err)
	}
}

// handleListCertificateAssociations handles listing all certificate associations
func (b *GeminiBackend) handleListCertificateAssociations(replier *BackendReplier) {
	associations, err := b.certificateManager.ListAssociations()
	if err != nil {
		response := CertificateResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to load certificate associations: %v", err),
		}
		b.sendCertificateResponse(replier, response)
		return
	}

	// We need to send the associations in a way the frontend can understand
	// The frontend expects a map where keys are domains and values are certificate IDs
	type AssociationsResponse struct {
		Success      bool              `json:"success"`
		Associations map[string]string `json:"associations,omitempty"`
		Error        string            `json:"error,omitempty"`
	}

	assocResponse := AssociationsResponse{
		Success:      true,
		Associations: associations,
	}

	jsonResponse, err := json.Marshal(assocResponse)
	if err != nil {
		return
	}

	// 614 updates the association list in the settings page without the
	// page reload that CERTIFICATE_SELECT_RESPONSE (607) triggers.
	err = replier.SendMessage(CERTIFICATE_ASSOCIATIONS, string(jsonResponse))
	if err != nil {
		logError("%v", err)
	}
}

// handleInputResponse handles the frontend's reply to an input request
// (INPUT_RESPONSE, type 402). Per the Gemini specification, after a server
// returns status 10 (input required) or 11 (sensitive input required), the
// client re-issues the request with the user's input URL-encoded and appended
// to the URL as a query string.
func (b *GeminiBackend) handleInputResponse(replier *BackendReplier, content string) {
	var resp struct {
		URL   string `json:"url"`
		Input string `json:"input"`
	}
	if err := json.Unmarshal([]byte(content), &resp); err != nil {
		return // Malformed reply; nothing sensible to do
	}
	if resp.URL == "" {
		return
	}

	lowerURL := strings.ToLower(resp.URL)
	var inputURL string
	var err error
	if strings.HasPrefix(lowerURL, "gopher://") || strings.HasPrefix(lowerURL, "gophers://") {
		// Gopher search: the query is appended to the selector separated by a
		// tab (percent-encoded as %09 in the URL).
		inputURL, err = buildGopherSearchURL(resp.URL, resp.Input)
	} else {
		inputURL, err = buildGeminiInputURL(resp.URL, resp.Input)
	}
	if err != nil {
		gen := b.requestSeq.Add(1)
		b.sendError(replier, resp.URL, fmt.Sprintf("Failed to build input URL: %v", err), gen)
		return
	}

	gen := b.requestSeq.Add(1)
	go b.fetchGeminiPageWithRedirectCount(replier, inputURL, 0, gen)
}

// buildGeminiInputURL appends user input to a Gemini URL as a query string.
// Any query or fragment already present on the prompt URL is replaced, which
// matches how Gemini servers advertise input endpoints (status 10/11 URLs
// normally carry no meaningful query of their own).
func buildGeminiInputURL(baseURL, userInput string) (string, error) {
	parsedURL, err := url.Parse(baseURL)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %v", err)
	}
	if parsedURL.Host == "" {
		return "", fmt.Errorf("invalid URL (no host): %s", baseURL)
	}

	// Percent-encode the input for safe inclusion in a query string
	// (url.QueryEscape uses '+' for spaces; the Gemini spec expects %20).
	encoded := url.QueryEscape(userInput)
	encoded = strings.ReplaceAll(encoded, "+", "%20")

	parsedURL.RawQuery = encoded
	parsedURL.Fragment = ""
	if encoded == "" {
		// Preserve an explicit trailing '?' so an empty submission still
		// results in a request with an (empty) query component.
		parsedURL.ForceQuery = true
	}

	return parsedURL.String(), nil
}

// sendInputRequest sends an input request to the frontend
func (b *GeminiBackend) sendInputRequest(replier *BackendReplier, geminiURL, prompt string, sensitive bool, gen uint64) {
	if b.stale(gen) {
		return
	}
	request := InputRequest{
		Prompt:    prompt,
		Sensitive: sensitive,
		URL:       geminiURL,
	}

	jsonRequest, err := json.Marshal(request)
	if err != nil {
		b.sendError(replier, geminiURL, "Failed to create input request", gen)
		return
	}

	err = replier.SendMessage(INPUT_REQUEST, string(jsonRequest))
	if err != nil {
		logError("%v", err)
	}
}

// sendCertificateSelectRequest sends a certificate selection request to the frontend
func (b *GeminiBackend) sendCertificateSelectRequest(replier *BackendReplier, geminiURL, prompt, meta string, gen uint64) {
	if b.stale(gen) {
		return
	}
	// Get list of available certificates
	certificates, err := b.certificateManager.ListCertificates()
	if err != nil {
		b.sendError(replier, geminiURL, fmt.Sprintf("Certificate required: %s - %s", prompt, meta), gen)
		return
	}

	request := CertificateSelectRequest{
		Prompt:       prompt,
		Meta:         meta,
		URL:          geminiURL,
		Certificates: publicCertificates(certificates),
	}

	jsonRequest, err := json.Marshal(request)
	if err != nil {
		b.sendError(replier, geminiURL, fmt.Sprintf("Certificate required: %s - %s", prompt, meta), gen)
		return
	}

	err = replier.SendMessage(CERTIFICATE_SELECT, string(jsonRequest))
	if err != nil {
		b.sendError(replier, geminiURL, fmt.Sprintf("Certificate required: %s - %s", prompt, meta), gen)
	}
}

// handleSaveSettings handles saving updated settings
func (b *GeminiBackend) handleSaveSettings(replier *BackendReplier, content string) {
	// Parse content as JSON settings object. Sync fields are pointers so an
	// older/partial payload (e.g. the General tab) cannot clear them.
	var newSettings struct {
		Padding     int     `json:"padding"`
		TextSize    int     `json:"textSize"`
		Homepage    string  `json:"homepage"`
		ProxyURL    string  `json:"proxyUrl"`
		ProxyPort   int     `json:"proxyPort"`
		SyncEnabled *bool   `json:"syncEnabled"`
		SyncServer  *string `json:"syncServer"`
	}
	if err := json.Unmarshal([]byte(content), &newSettings); err != nil {
		response := SettingsResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to parse settings data: %v", err),
		}
		b.sendSettingsResponse(replier, response)
		return
	}

	// Load current settings to preserve bookmarks and other data not managed by frontend
	currentSettings, err := b.settingsManager.LoadSettings()
	if err != nil {
		response := SettingsResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to load current settings: %v", err),
		}
		b.sendSettingsResponse(replier, response)
		return
	}

	// Update only the settings that are managed by the frontend
	// Preserve bookmarks as they're managed separately
	currentSettings.Padding = newSettings.Padding
	currentSettings.TextSize = newSettings.TextSize
	currentSettings.Homepage = newSettings.Homepage
	currentSettings.ProxyURL = newSettings.ProxyURL
	currentSettings.ProxyPort = newSettings.ProxyPort
	if newSettings.SyncEnabled != nil {
		currentSettings.SyncEnabled = *newSettings.SyncEnabled
	}
	if newSettings.SyncServer != nil {
		currentSettings.SyncServer = strings.TrimSpace(*newSettings.SyncServer)
	}

	// Save updated settings
	if err := b.settingsManager.SaveSettings(currentSettings); err != nil {
		response := SettingsResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to save settings: %v", err),
		}
		b.sendSettingsResponse(replier, response)
		return
	}

	// Send success response with updated settings
	response := SettingsResponse{
		Success:  true,
		Settings: currentSettings,
	}
	b.sendSettingsResponse(replier, response)
}

// handleGetSettings handles getting current settings
func (b *GeminiBackend) handleGetSettings(replier *BackendReplier) {
	settings, err := b.settingsManager.LoadSettings()
	if err != nil {
		response := SettingsResponse{
			Success: false,
			Error:   fmt.Sprintf("Failed to load settings: %v", err),
		}
		b.sendSettingsResponse(replier, response)
		return
	}

	// Create a copy of settings without scaleFactor (frontend-only property)
	settingsToSend := Settings{
		Padding:      settings.Padding,
		TextSize:     settings.TextSize,
		Homepage:     settings.Homepage,
		Bookmarks:    settings.Bookmarks,
		BypassedURLs: settings.BypassedURLs,
		ProxyURL:     settings.ProxyURL,
		ProxyPort:    settings.ProxyPort,
		SyncEnabled:  settings.SyncEnabled,
		SyncServer:   settings.SyncServer,
	}

	response := SettingsResponse{
		Success:  true,
		Settings: settingsToSend,
	}
	b.sendSettingsResponse(replier, response)
}

// sendSettingsResponse sends a settings response to the frontend
func (b *GeminiBackend) sendSettingsResponse(replier *BackendReplier, response SettingsResponse) {
	jsonResponse, err := json.Marshal(response)
	if err != nil {
		return
	}

	err = replier.SendMessage(SETTINGS_RESPONSE, string(jsonResponse))
	if err != nil {
		logError("%v", err)
	}
}

// verifyCertificate decides whether a Gemini server certificate is acceptable:
// the user's per-host bypass, then expiry, then trust-on-first-use pinning.
func (b *GeminiBackend) verifyCertificate(host, fingerprint string, cert *x509.Certificate, bypassed bool) error {
	if bypassed {
		return nil
	}
	if cert == nil {
		return fmt.Errorf("no certificate presented")
	}
	now := time.Now()
	if now.Before(cert.NotBefore) {
		return fmt.Errorf("certificate not yet valid")
	}
	if now.After(cert.NotAfter) {
		return fmt.Errorf("certificate has expired")
	}
	if b.knownHosts == nil {
		return nil
	}
	return b.knownHosts.Check(host, fingerprint)
}

// handleCertificateTrust records a certificate fingerprint the user accepted
// after a fingerprint change (CERTIFICATE_TRUST_NEW). The frontend then asks
// for the page again.
func (b *GeminiBackend) handleCertificateTrust(replier *BackendReplier, content string) {
	var req struct {
		URL         string `json:"url"`
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.Unmarshal([]byte(content), &req); err != nil {
		return
	}
	host := hostnameOf(req.URL)
	if host == "" || b.knownHosts == nil {
		return
	}
	if err := b.knownHosts.Trust(host, req.Fingerprint); err != nil {
	}
}

// sendCertificateChanged tells the frontend that the host presented a
// different certificate than the one stored, so the user can confirm it.
func (b *GeminiBackend) sendCertificateChanged(replier *BackendReplier, url string, mismatch *knownHostsError, gen uint64) {
	if b.stale(gen) {
		return
	}
	response := struct {
		URL            string `json:"url"`
		Host           string `json:"host"`
		OldFingerprint string `json:"oldFingerprint"`
		NewFingerprint string `json:"newFingerprint"`
	}{
		URL:            url,
		Host:           mismatch.Host,
		OldFingerprint: mismatch.Stored,
		NewFingerprint: mismatch.Presented,
	}
	jsonResponse, err := json.Marshal(response)
	if err != nil {
		return
	}
	if err := replier.SendMessage(CERTIFICATE_CHANGED, string(jsonResponse)); err != nil {
		logError("send certificate change: %v", err)
	}
}

// geminiTargetHost returns the host:port to dial for a Gemini URL: the URL's
// own port if present (and IPv6 literals bracketed), otherwise 1965.
func geminiTargetHost(parsedURL *url.URL) string {
	port := parsedURL.Port()
	if port == "" {
		port = "1965"
	}
	return net.JoinHostPort(parsedURL.Hostname(), port)
}

// handlePageRequest fetches a page. When cacheFirst is set (back/forward and
// session restore) a cached copy is served without touching the network;
// otherwise the network is always used and a successful result updates the
// page cache.
func (b *GeminiBackend) handlePageRequest(replier *BackendReplier, rawURL string, gen uint64, cacheFirst bool) {
	if b.stale(gen) {
		return
	}
	if cacheFirst && b.pageCache != nil {
		if content, plain, ok := b.pageCache.Get(rawURL); ok {
			b.sendResponse(replier, rawURL, content, plain, gen)
			return
		}
	}
	b.fetchGeminiPageWithRedirectCount(replier, rawURL, 0, gen)
}

// handleGetSession sends the saved session (history and last shown URL).
func (b *GeminiBackend) handleGetSession(replier *BackendReplier) {
	session := Session{History: []string{}, HistoryIndex: -1}
	if b.session != nil {
		session = b.session.Load()
		if session.History == nil {
			session.History = []string{}
		}
	}
	data, err := json.Marshal(session)
	if err != nil {
		return
	}
	if err := replier.SendMessage(SESSION_RESPONSE, string(data)); err != nil {
		logError("send session: %v", err)
	}
}

// handleSaveSession persists the session sent by the frontend.
func (b *GeminiBackend) handleSaveSession(content string) {
	if b.session == nil {
		return
	}
	var session Session
	if err := json.Unmarshal([]byte(content), &session); err != nil {
		logError("parse session: %v", err)
		return
	}
	if err := b.session.Save(normalizeSession(session)); err != nil {
		logError("save session: %v", err)
	}
}

// handleListKnownHosts sends the TOFU pinned hosts to the frontend.
func (b *GeminiBackend) handleListKnownHosts(replier *BackendReplier) {
	hosts := b.knownHosts.List()
	response := struct {
		Success bool              `json:"success"`
		Hosts   map[string]string `json:"hosts"`
	}{Success: true, Hosts: hosts}
	data, err := json.Marshal(response)
	if err != nil {
		return
	}
	if err := replier.SendMessage(KNOWN_HOSTS_RESPONSE, string(data)); err != nil {
		logError("send known hosts: %v", err)
	}
}

// handleForgetKnownHost forgets a pinned fingerprint, then replies with the
// updated list.
func (b *GeminiBackend) handleForgetKnownHost(replier *BackendReplier, content string) {
	host := strings.TrimSpace(content)
	if host != "" && b.knownHosts != nil {
		if err := b.knownHosts.Remove(host); err != nil {
			logError("forget known host %s: %v", host, err)
		}
	}
	b.handleListKnownHosts(replier)
}

// handleRemoveBypass removes a host from the certificate bypass list (memory
// and settings) and answers with fresh settings so the UI updates.
func (b *GeminiBackend) handleRemoveBypass(replier *BackendReplier, content string) {
	host := hostnameOf(strings.TrimSpace(content))
	if host != "" {
		b.bypassedURLsMutex.Lock()
		delete(b.bypassedURLs, host)
		b.bypassedURLsMutex.Unlock()

		if settings, err := b.settingsManager.LoadSettings(); err == nil {
			kept := make([]string, 0, len(settings.BypassedURLs))
			changed := false
			for _, entry := range settings.BypassedURLs {
				if hostnameOf(entry) == host {
					changed = true
					continue
				}
				kept = append(kept, entry)
			}
			if changed {
				settings.BypassedURLs = kept
				if err := b.settingsManager.SaveSettings(settings); err != nil {
					logError("save bypass removal: %v", err)
				}
			}
		}
	}
	b.handleGetSettings(replier)
}

// handlePageInfo reports the current page's host, its pinned certificate
// fingerprint (TOFU) and whether certificate validation is bypassed.
func (b *GeminiBackend) handlePageInfo(replier *BackendReplier, content string) {
	var req struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(content), &req); err != nil {
		return
	}
	host := hostnameOf(req.URL)
	fingerprint := ""
	if host != "" {
		if fp, ok := b.knownHosts.List()[host]; ok {
			fingerprint = fp
		}
	}
	// Associated client identity for this host (presented when the server asks).
	clientFP := ""
	clientSubject := ""
	if host != "" {
		if fp, err := b.certificateManager.GetCertificateForDomain(host); err == nil && fp != "" {
			clientFP = fp
			if certs, err := b.certificateManager.ListCertificates(); err == nil {
				for _, c := range certs {
					if c.Fingerprint == fp {
						clientSubject = c.Subject
						break
					}
				}
			}
		}
	}
	// Feed subscription state for this exact page URL.
	subscribed := false
	feedType := ""
	if b.bookmarkStore != nil {
		if recs, _, _, _, err := b.bookmarkStore.Snapshot(); err == nil {
			for _, rec := range recs {
				if rec.URL != req.URL || !hasTag(rec.Tags, ".subscribed") || hasTag(rec.Tags, ".trash") {
					continue
				}
				subscribed = true
				feedType = "gemini"
				if hasTag(rec.Tags, ".tinylog") {
					feedType = "tinylog"
				} else if hasTag(rec.Tags, ".headings") {
					feedType = "headings"
				} else if hasTag(rec.Tags, ".autodetect") {
					feedType = "autodetect"
				}
				break
			}
		}
	}
	response := struct {
		Success           bool   `json:"success"`
		URL               string `json:"url"`
		Host              string `json:"host"`
		Fingerprint       string `json:"fingerprint"`
		Bypassed          bool   `json:"bypassed"`
		ClientFingerprint string `json:"clientFingerprint,omitempty"`
		ClientSubject     string `json:"clientSubject,omitempty"`
		Subscribed        bool   `json:"subscribed"`
		FeedType          string `json:"feedType,omitempty"`
	}{
		Success:           true,
		URL:               req.URL,
		Host:              host,
		Fingerprint:       fingerprint,
		Bypassed:          b.isBypassedURL(req.URL),
		ClientFingerprint: clientFP,
		ClientSubject:     clientSubject,
		Subscribed:        subscribed,
		FeedType:          feedType,
	}
	data, err := json.Marshal(response)
	if err != nil {
		return
	}
	if err := replier.SendMessage(PAGE_INFO_RESPONSE, string(data)); err != nil {
		logError("send page info: %v", err)
	}
}

// maxResponseSize caps how much a Gemini server can make the backend read: the
// result is sent to the frontend as one AppLoad message (MAX_PACKAGE_SIZE).
const maxResponseSize = 8 * 1024 * 1024

// requestTimeout bounds a whole Gemini request (dial, TLS handshake, write,
// read) so a stalled server cannot hold a goroutine and connection open.
const requestTimeout = 30 * time.Second

// fetchGeminiPageWithRedirectCount retrieves content from a Gemini URL with redirect loop protection
func (b *GeminiBackend) fetchGeminiPageWithRedirectCount(replier *BackendReplier, geminiURL string, redirectCount int, gen uint64) {
	// This request was superseded by a newer navigation; drop it silently.
	if b.stale(gen) {
		return
	}
	// Check for redirect loops (max 5 redirects as per Gemini spec)
	if redirectCount >= 5 {
		b.sendError(replier, geminiURL, "Too many redirects (max 5)", gen)
		return
	}
	// Validate and parse the URL
	parsedURL, err := url.Parse(geminiURL)
	if err != nil {
		b.sendError(replier, geminiURL, fmt.Sprintf("Invalid URL: %v", err), gen)
		return
	}

	// Check if this is an HTTP/HTTPS URL and we have a proxy configured
	settings, _ := b.settingsManager.LoadSettings()
	isProxyConfigured := settings.ProxyURL != "" && settings.ProxyPort > 0

	if parsedURL.Scheme != "gemini" && parsedURL.Scheme != "gopher" && parsedURL.Scheme != "gophers" &&
		parsedURL.Scheme != "http" && parsedURL.Scheme != "https" {
		b.sendError(replier, geminiURL, "URL must use gemini://, gopher://, gophers://, http://, or https:// scheme", gen)
		return
	}

	// Gopher is a separate plaintext protocol (port 70); it has no redirects,
	// TLS certificates (except gophers://) or Gemini status codes.
	if parsedURL.Scheme == "gopher" || parsedURL.Scheme == "gophers" {
		b.fetchGopherPage(replier, geminiURL, gen)
		return
	}

	// For HTTP/HTTPS URLs, we need a proxy to translate them to Gemini
	if (parsedURL.Scheme == "http" || parsedURL.Scheme == "https") && !isProxyConfigured {
		b.sendError(replier, geminiURL, "HTTP/HTTPS URLs require a proxy to be configured in Settings", gen)
		return
	}

	// Check if there's a certificate associated with this domain
	fingerprint, err := b.certificateManager.GetCertificateForDomain(parsedURL.Hostname())
	var certificates []tls.Certificate
	if err == nil && fingerprint != "" {
		// Load the certificate by its fingerprint
		cert, err := b.loadCertificateByFingerprint(fingerprint)
		if err == nil {
			certificates = []tls.Certificate{cert}
		}
	}

	// Create TLS connection.
	// Gemini has no CA system: servers use self-signed certificates and the
	// client is expected to pin the first fingerprint it sees for a host and
	// complain when it changes (trust on first use). verifyCertificate does
	// that, plus the expiry check and the per-host user bypass.
	host := parsedURL.Hostname()
	config := &tls.Config{
		InsecureSkipVerify: true, // verification is done in VerifyPeerCertificate
		ServerName:         host,
		NextProtos:         []string{"gemini"},
		Certificates:       certificates, // Use client certificate if available
		VerifyPeerCertificate: func(rawCerts [][]byte, verifiedChains [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return fmt.Errorf("no certificates provided")
			}
			cert, err := x509.ParseCertificate(rawCerts[0])
			if err != nil {
				return fmt.Errorf("failed to parse certificate: %v", err)
			}
			fingerprint := fmt.Sprintf("%x", sha256.Sum256(cert.Raw))
			return b.verifyCertificate(host, fingerprint, cert, b.isBypassedURL(geminiURL))
		},
	}

	var conn *tls.Conn
	var targetHost string

	if (parsedURL.Scheme == "http" || parsedURL.Scheme == "https") && isProxyConfigured {
		// Use proxy for HTTP/HTTPS URLs
		targetHost = fmt.Sprintf("%s:%d", settings.ProxyURL, settings.ProxyPort)
		// For HTTP/HTTPS URLs via proxy, we need to modify how the request is sent
		// The proxy should receive the original URL as part of the request
	} else {
		// Direct connection for Gemini URLs or when no proxy is needed.
		targetHost = geminiTargetHost(parsedURL)
	}

	// Establish connection
	conn, err = tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", targetHost, config)
	if err != nil {
		// A changed certificate needs the user's confirmation, not a generic error.
		var mismatch *knownHostsError
		if errors.As(err, &mismatch) {
			b.sendCertificateChanged(replier, geminiURL, mismatch, gen)
			return
		}
		// Check if this is a certificate expiration error
		errStr := err.Error()
		if strings.Contains(errStr, "certificate has expired") {
			// Send certificate expired message to frontend
			b.sendCertificateExpired(replier, geminiURL, errStr, gen)
			return
		}
		b.sendError(replier, geminiURL, fmt.Sprintf("Connection failed: %v", err), gen)
		return
	}
	defer conn.Close()

	// Bound the whole exchange so a stalled server cannot hang the request forever.
	if err := conn.SetDeadline(time.Now().Add(requestTimeout)); err != nil {
		b.sendError(replier, geminiURL, fmt.Sprintf("Failed to set deadline: %v", err), gen)
		return
	}

	// Send request
	var request string
	if (parsedURL.Scheme == "http" || parsedURL.Scheme == "https") && isProxyConfigured {
		// For HTTP/HTTPS URLs via proxy, send the original URL as the request
		// The proxy should understand this format
		request = geminiURL + "\r\n"
	} else {
		// For direct Gemini connections, send the URL as normal
		request = geminiURL + "\r\n"
	}
	_, err = conn.Write([]byte(request))
	if err != nil {
		b.sendError(replier, geminiURL, fmt.Sprintf("Failed to send request: %v", err), gen)
		return
	}

	// Read response, capped so a huge page cannot exhaust memory or exceed
	// the single AppLoad message limit.
	response, err := io.ReadAll(io.LimitReader(conn, maxResponseSize+1))
	if err != nil {
		b.sendError(replier, geminiURL, fmt.Sprintf("Failed to read response: %v", err), gen)
		return
	}
	if len(response) > maxResponseSize {
		b.sendError(replier, geminiURL, fmt.Sprintf("Response too large (limit %d MB)", maxResponseSize/(1024*1024)), gen)
		return
	}

	if len(response) < 3 {
		b.sendError(replier, geminiURL, "Invalid response from server", gen)
		return
	}

	// Parse status line
	statusLine := strings.TrimSpace(string(response[:3]))
	// Keep raw content for binary data handling
	rawContent := response[3:]
	content := string(rawContent)

	// Handle redirects (status codes starting with 3)
	if strings.HasPrefix(statusLine, "3") {
		// Handle redirect by following it
		redirectURL := strings.TrimSpace(content)

		// Resolve relative URLs
		if !strings.HasPrefix(redirectURL, "gemini://") {
			// Handle relative redirects
			baseURL, err := url.Parse(geminiURL)
			if err != nil {
				b.sendError(replier, geminiURL, fmt.Sprintf("Failed to parse base URL for redirect: %v", err), gen)
				return
			}

			redirectURLParsed, err := baseURL.Parse(redirectURL)
			if err != nil {
				b.sendError(replier, geminiURL, fmt.Sprintf("Failed to resolve relative redirect URL: %v", err), gen)
				return
			}

			redirectURL = redirectURLParsed.String()
		}

		// Follow the redirect by making a new request with incremented redirect count
		// (same request generation, it is still the same navigation).
		b.fetchGeminiPageWithRedirectCount(replier, redirectURL, redirectCount+1, gen)
		return
	}

	// Handle different status codes
	switch statusLine {
	case "10":
		// Input required
		b.sendInputRequest(replier, geminiURL, content, false, gen)
		return
	case "11":
		// Sensitive input required
		b.sendInputRequest(replier, geminiURL, content, true, gen)
		return
	case "20":
		// Success. Per the spec the first line after the status line carries
		// the MIME meta type; absent that, the body is gemtext as before.
		metaLine := firstLineOf(rawContent)
		base, hasMime := geminiMetaMime(metaLine)
		if strings.HasPrefix(base, "image/") {
			b.serveImageContent(replier, geminiURL, metaLine, rawContent, gen)
			return
		}
		if hasMime {
			body := afterFirstLine(rawContent)
			switch {
			case base == "text/gemini":
				b.sendPage(replier, geminiURL, string(body), false, gen)
			case strings.HasPrefix(base, "text/"):
				// text/plain etc: render verbatim, never interpreted as gemtext.
				b.sendPage(replier, geminiURL, string(body), true, gen)
			default:
				b.sendPage(replier, geminiURL, unsupportedContentMessage(base), true, gen)
			}
			return
		}
		b.sendPage(replier, geminiURL, string(rawContent), false, gen)
	case "21":
		// Success - other MIME type (including images)
		mimeType := firstLineOf(rawContent)

		// Check if this is an image MIME type
		if strings.HasPrefix(mimeType, "image/") {
			b.serveImageContent(replier, geminiURL, mimeType, rawContent, gen)
			return
		}
		// For other binary content, send a notification (specific message for
		// known types this device cannot display)
		b.sendPage(replier, geminiURL, unsupportedContentMessage(mimeType), true, gen)
	case "60":
		// Client certificate required
		b.sendCertificateSelectRequest(replier, geminiURL, "Client certificate required", content, gen)
	case "61":
		// Temporary certificate required
		b.sendCertificateSelectRequest(replier, geminiURL, "Temporary certificate required", content, gen)
	case "62":
		// Authorized certificate required
		b.sendCertificateSelectRequest(replier, geminiURL, "Authorized certificate required", content, gen)
	default:
		// Error status
		b.sendError(replier, geminiURL, fmt.Sprintf("Server returned status %s: %s", statusLine, content), gen)
	}
}

// sendPage sends a successful text page and stores it in the page cache so
// back/forward and session restore can show it without the network.
func (b *GeminiBackend) sendPage(replier *BackendReplier, url, content string, plainText bool, gen uint64) {
	if b.stale(gen) {
		return
	}
	if b.pageCache != nil {
		b.pageCache.Put(url, content, plainText)
	}
	b.sendResponse(replier, url, content, plainText, gen)
}

// sendResponse sends a successful response to the frontend
func (b *GeminiBackend) sendResponse(replier *BackendReplier, url, content string, plainText bool, gen uint64) {
	if b.stale(gen) {
		return
	}
	response := GeminiResponse{
		Success:   true,
		URL:       url,
		Content:   content,
		PlainText: plainText,
	}

	jsonResponse, err := json.Marshal(response)
	if err != nil {
		return
	}

	err = replier.SendMessage(GEMINI_RESPONSE, string(jsonResponse))
	if err != nil {
		logError("%v", err)
	}
}

// sendError sends an error response to the frontend
func (b *GeminiBackend) sendError(replier *BackendReplier, url, errorMsg string, gen uint64) {
	if b.stale(gen) {
		return
	}
	response := GeminiResponse{
		Success: false,
		URL:     url,
		Error:   errorMsg,
	}

	jsonResponse, err := json.Marshal(response)
	if err != nil {
		return
	}

	err = replier.SendMessage(GEMINI_RESPONSE, string(jsonResponse))
	if err != nil {
		logError("%v", err)
	}
}

// sendCertificateExpired sends a certificate expired notification to the frontend
func (b *GeminiBackend) sendCertificateExpired(replier *BackendReplier, url, errorMsg string, gen uint64) {
	if b.stale(gen) {
		return
	}
	response := GeminiResponse{
		Success: false,
		URL:     url,
		Error:   errorMsg,
	}

	jsonResponse, err := json.Marshal(response)
	if err != nil {
		return
	}

	err = replier.SendMessage(CERTIFICATE_EXPIRED, string(jsonResponse))
	if err != nil {
		logError("%v", err)
	}
}

// hostnameOf returns the hostname of a URL string, falling back to the raw
// string itself when it cannot be parsed (e.g. it is already a bare host).
func hostnameOf(rawURL string) string {
	if rawURL == "" {
		return ""
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Hostname() == "" {
		return rawURL
	}
	return parsed.Hostname()
}

// addBypassedURL records a host whose certificate validation is bypassed.
// Bypasses are tracked per host (not per exact URL): a certificate belongs to
// the whole host, so once the user accepts it every path on that host benefits.
// The entry is also saved to settings so it survives restarts.
func (b *GeminiBackend) addBypassedURL(url string) {
	host := hostnameOf(url)
	if host == "" {
		return
	}

	b.bypassedURLsMutex.Lock()
	b.bypassedURLs[host] = true
	b.bypassedURLsMutex.Unlock()

	// Also save to settings for persistence
	settings, err := b.settingsManager.LoadSettings()
	if err != nil {
		return
	}

	// Check if the host is already in the list
	for _, existingURL := range settings.BypassedURLs {
		if hostnameOf(existingURL) == host {
			return // Already in the list
		}
	}

	// Add to the list and save
	settings.BypassedURLs = append(settings.BypassedURLs, host)
	if err := b.settingsManager.SaveSettings(settings); err != nil {
	}
}

// isBypassedURL checks if certificate validation is bypassed for the host of
// the given URL. First checks the in-memory cache, then the settings file
// (which may contain entries saved as bare hosts or, for backwards
// compatibility, as full URLs).
func (b *GeminiBackend) isBypassedURL(url string) bool {
	host := hostnameOf(url)
	if host == "" {
		return false
	}

	// Check in-memory cache first
	b.bypassedURLsMutex.RLock()
	bypassed, exists := b.bypassedURLs[host]
	b.bypassedURLsMutex.RUnlock()
	if exists {
		return bypassed
	}

	// Check settings file
	settings, err := b.settingsManager.LoadSettings()
	if err != nil {
		return false
	}

	for _, bypassedURL := range settings.BypassedURLs {
		if hostnameOf(bypassedURL) == host {
			// Add to in-memory cache for faster future checks
			b.bypassedURLsMutex.Lock()
			b.bypassedURLs[host] = true
			b.bypassedURLsMutex.Unlock()
			return true
		}
	}

	return false
}

// ImageResponse represents an image response structure sent to the frontend
type ImageResponse struct {
	Success   bool   `json:"success"`
	URL       string `json:"url"`
	ImagePath string `json:"imagePath"`
	MimeType  string `json:"mimeType"`
	Error     string `json:"error,omitempty"`
	// IsInline indicates if this is an inline image (displayed in content flow)
	IsInline bool `json:"isInline"`
}

// geminiMetaMime reports whether a 20 response's first line is a MIME type
// (e.g. "text/gemini; charset=utf-8") and returns its lower-cased base type.
func geminiMetaMime(firstLine string) (string, bool) {
	base := strings.ToLower(strings.TrimSpace(strings.SplitN(firstLine, ";", 2)[0]))
	if strings.ContainsAny(base, " \t") || !strings.Contains(base, "/") {
		return "", false
	}
	parts := strings.SplitN(base, "/", 2)
	if parts[0] == "" || parts[1] == "" {
		return "", false
	}
	return base, true
}

// afterFirstLine returns the bytes after the first newline of a raw response.
func afterFirstLine(raw []byte) []byte {
	idx := bytes.IndexByte(raw, '\n')
	if idx < 0 || idx == len(raw)-1 {
		return nil
	}
	return raw[idx+1:]
}

// firstLineOf returns the trimmed first line of a raw response body without
// converting the whole body to a string (important for binary payloads).
func firstLineOf(raw []byte) string {
	end := bytes.IndexByte(raw, '\n')
	if end < 0 {
		end = len(raw)
	}
	// Strip a trailing carriage return if the server used CRLF line endings.
	return strings.TrimSpace(strings.TrimSuffix(string(raw[:end]), "\r"))
}

// unsupportedContentMessage returns a user-facing message for MIME types the
// device cannot display. Known families get a specific explanation.
func unsupportedContentMessage(mimeType string) string {
	switch {
	case strings.HasPrefix(mimeType, "audio/"):
		return fmt.Sprintf("Audio content (%s) is not supported on this device.", mimeType)
	case strings.HasPrefix(mimeType, "video/"):
		return fmt.Sprintf("Video content (%s) is not supported on this device.", mimeType)
	case mimeType == "application/pdf":
		return "PDF documents cannot be displayed on this device."
	case strings.HasPrefix(mimeType, "application/zip") ||
		(strings.HasPrefix(mimeType, "application/x-") && strings.Contains(mimeType, "compress")) ||
		strings.Contains(mimeType, "archive"):
		return fmt.Sprintf("Archive content (%s) cannot be opened on this device.", mimeType)
	default:
		return "[Binary content - not displaying]"
	}
}

// serveImageContent extracts binary image data (everything after the MIME
// type line) and hands it to handleImageContent as raw bytes.
func (b *GeminiBackend) serveImageContent(replier *BackendReplier, geminiURL, mimeType string, rawContent []byte, gen uint64) {
	if b.stale(gen) {
		return
	}
	firstNewline := bytes.IndexByte(rawContent, '\n')
	if firstNewline != -1 && firstNewline < len(rawContent)-1 {
		b.handleImageContent(replier, geminiURL, mimeType, rawContent[firstNewline+1:], gen)
		return
	}
	// No data after the MIME type line
	b.handleImageContent(replier, geminiURL, mimeType, nil, gen)
}

// imageCacheDir returns the directory for cached inline images
// (~/.cache/irilon/images). Images are stored under the SHA-256 of their URL,
// so revisiting a page reuses the file instead of re-downloading it, and no
// temp files are left behind in /tmp.
func imageCacheDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "irilon", "images")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return dir, nil
}

// imageExtension maps an image MIME type to a file extension for the cache.
func imageExtension(mimeType string) string {
	base := strings.ToLower(strings.TrimSpace(strings.Split(mimeType, ";")[0]))
	switch base {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/gif":
		return ".gif"
	case "image/webp":
		return ".webp"
	case "image/svg+xml":
		return ".svg"
	case "image/bmp":
		return ".bmp"
	case "image/x-icon", "image/vnd.microsoft.icon":
		return ".ico"
	default:
		return ".img"
	}
}

// handleImageContent processes binary image content by writing it to the image
// cache (keyed by URL) and sending the path to the frontend.
func (b *GeminiBackend) handleImageContent(replier *BackendReplier, geminiURL, mimeType string, rawData []byte, gen uint64) {
	if b.stale(gen) {
		return
	}
	dir, err := imageCacheDir()
	if err != nil {
		b.sendImageError(replier, geminiURL, fmt.Sprintf("Failed to create image cache directory: %v", err), gen)
		return
	}
	sum := sha256.Sum256([]byte(geminiURL))
	imagePath := filepath.Join(dir, fmt.Sprintf("%x%s", sum, imageExtension(mimeType)))

	// Reuse the cached file if the same URL was already fetched.
	if info, err := os.Stat(imagePath); err == nil && info.Size() > 0 {
		now := time.Now()
		os.Chtimes(imagePath, now, now)
	} else {
		if err := writeFileAtomic(imagePath, rawData, 0600); err != nil {
			b.sendImageError(replier, geminiURL, fmt.Sprintf("Failed to write image data: %v", err), gen)
			return
		}
	}

	// Send a special image response to the frontend
	response := ImageResponse{
		Success:   true,
		URL:       geminiURL,
		ImagePath: imagePath,
		MimeType:  mimeType,
		IsInline:  true, // Mark as inline image response
	}

	jsonResponse, err := json.Marshal(response)
	if err != nil {
		b.sendImageError(replier, geminiURL, fmt.Sprintf("Failed to prepare image response: %v", err), gen)
		return
	}

	err = replier.SendMessage(INLINE_IMAGE_RESPONSE, string(jsonResponse))
	if err != nil {
		logError("%v", err)
	}
}

// sendImageError sends an error response specifically for image handling
func (b *GeminiBackend) sendImageError(replier *BackendReplier, url, errorMsg string, gen uint64) {
	if b.stale(gen) {
		return
	}
	response := ImageResponse{
		Success: false,
		URL:     url,
		Error:   errorMsg,
	}

	jsonResponse, err := json.Marshal(response)
	if err != nil {
		return
	}

	err = replier.SendMessage(GEMINI_RESPONSE, string(jsonResponse))
	if err != nil {
		logError("%v", err)
	}
}

func main() {
	if len(os.Args) < 2 {
		logError("usage: %s <appload socket path>", os.Args[0])
		os.Exit(1)
	}

	socketPath := os.Args[1]

	// Initialize certificate manager
	certificateManager, err := NewCertificateManager()
	if err != nil {
		logError("certificate manager: %v", err)
		os.Exit(1)
	}

	// Initialize settings manager
	settingsManager, err := NewSettingsManager()
	if err != nil {
		logError("settings manager: %v", err)
		os.Exit(1)
	}

	// Trim old cached images and pages from previous sessions.
	if dir, err := imageCacheDir(); err == nil {
		pruneCacheDir(dir, 7*24*time.Hour, 200)
	}
	var pageCache *PageCache
	if cacheBase, err := os.UserCacheDir(); err == nil {
		pageDir := filepath.Join(cacheBase, "irilon", "pages")
		if err := os.MkdirAll(pageDir, 0700); err == nil {
			pruneCacheDir(pageDir, 7*24*time.Hour, 100)
			pageCache = NewPageCache(pageDir)
		}
	}

	bookmarkStore, err := NewBookmarkStore(certificateManager.certDir, settingsManager)
	if err != nil {
		logError("bookmark store: %v", err)
		os.Exit(1)
	}

	knownHosts := NewKnownHosts(filepath.Join(certificateManager.certDir, "known_hosts.json"))
	syncManager := NewSyncManager(certificateManager.certDir, settingsManager, bookmarkStore, certificateManager, knownHosts)

	backend := &GeminiBackend{
		certificateManager: certificateManager,
		settingsManager:    settingsManager,
		knownHosts:         knownHosts,
		pageCache:          pageCache,
		session:            NewSessionStore(filepath.Join(certificateManager.certDir, "session.json")),
		bookmarkStore:      bookmarkStore,
		syncManager:        syncManager,
		bypassedURLs:       make(map[string]bool),
	}
	backend.feeds = NewFeedManager(backend, bookmarkStore, certificateManager.certDir)
	syncManager.feeds = backend.feeds

	app, err := NewAppLoad(socketPath, backend)
	if err != nil {
		logError("appload connection: %v", err)
		os.Exit(1)
	}
	defer app.Close()

	err = app.Run()
	if err != nil {
		logError("run: %v", err)
	}
}
