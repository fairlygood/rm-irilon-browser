package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// maxCachedPageSize is the largest page body kept in the page cache. Bigger
// pages are simply re-fetched; they are rare and not worth the disk space.
const maxCachedPageSize = 512 * 1024

// pageCacheVersion tags cached page bodies. Bump it whenever the stored
// representation changes (e.g. the gopher menu -> gemtext translation) so
// old entries are ignored and re-fetched rather than shown with old rendering.
const pageCacheVersion = 2

// pruneCacheDir deletes files older than maxAge and caps the directory at
// maxFiles entries (oldest removed first). Used for both the image and page
// caches at startup.
func pruneCacheDir(dir string, maxAge time.Duration, maxFiles int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	type cachedFile struct {
		name    string
		modTime time.Time
	}
	var keep []cachedFile
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			os.Remove(filepath.Join(dir, e.Name()))
			continue
		}
		keep = append(keep, cachedFile{name: e.Name(), modTime: info.ModTime()})
	}
	if len(keep) > maxFiles {
		sort.Slice(keep, func(i, j int) bool { return keep[i].modTime.Before(keep[j].modTime) })
		for _, f := range keep[:len(keep)-maxFiles] {
			os.Remove(filepath.Join(dir, f.name))
		}
	}
}

// PageCache stores successfully fetched pages on disk keyed by URL so back,
// forward and session restore can show them without touching the network.
type PageCache struct {
	dir   string
	mutex sync.Mutex
}

type cachedPage struct {
	Version   int    `json:"version"`
	URL       string `json:"url"`
	Content   string `json:"content"`
	PlainText bool   `json:"plainText,omitempty"`
	FetchedAt string `json:"fetchedAt"`
}

func NewPageCache(dir string) *PageCache {
	return &PageCache{dir: dir}
}

func (pc *PageCache) pathFor(rawURL string) string {
	sum := sha256.Sum256([]byte(rawURL))
	return filepath.Join(pc.dir, fmt.Sprintf("%x.json", sum))
}

// Get returns the cached page content and whether it was rendered as plain
// text.
func (pc *PageCache) Get(rawURL string) (string, bool, bool) {
	if pc == nil || rawURL == "" {
		return "", false, false
	}
	pc.mutex.Lock()
	defer pc.mutex.Unlock()
	data, err := os.ReadFile(pc.pathFor(rawURL))
	if err != nil {
		return "", false, false
	}
	var page cachedPage
	if err := json.Unmarshal(data, &page); err != nil || page.URL != rawURL || page.Version != pageCacheVersion {
		return "", false, false
	}
	return page.Content, page.PlainText, true
}

// Put stores a page in the cache (sizes above maxCachedPageSize are skipped).
func (pc *PageCache) Put(rawURL, content string, plainText bool) {
	if pc == nil || rawURL == "" || len(content) > maxCachedPageSize {
		return
	}
	page := cachedPage{
		Version:   pageCacheVersion,
		URL:       rawURL,
		Content:   content,
		PlainText: plainText,
		FetchedAt: time.Now().UTC().Format(time.RFC3339),
	}
	data, err := json.Marshal(page)
	if err != nil {
		return
	}
	if err := os.MkdirAll(pc.dir, 0700); err != nil {
		return
	}
	pc.mutex.Lock()
	defer pc.mutex.Unlock()
	if err := writeFileAtomic(pc.pathFor(rawURL), data, 0600); err != nil {
		logError("page cache write: %v", err)
	}
}

// Session is the navigation state the frontend persists across runs.
type Session struct {
	History      []string `json:"history"`
	HistoryIndex int      `json:"historyIndex"`
	LastShownURL string   `json:"lastShownUrl"`
}

// SessionStore reads and writes session.json atomically.
type SessionStore struct {
	path  string
	mutex sync.Mutex
}

func NewSessionStore(path string) *SessionStore {
	return &SessionStore{path: path}
}

func emptySession() Session {
	return Session{History: []string{}, HistoryIndex: -1}
}

func (ss *SessionStore) Load() Session {
	if ss == nil {
		return emptySession()
	}
	ss.mutex.Lock()
	defer ss.mutex.Unlock()
	session := emptySession()
	data, err := os.ReadFile(ss.path)
	if err != nil {
		return emptySession()
	}
	if err := json.Unmarshal(data, &session); err != nil {
		return emptySession()
	}
	if session.History == nil {
		session.History = []string{}
	}
	if session.HistoryIndex < 0 || session.HistoryIndex >= len(session.History) {
		if len(session.History) > 0 {
			session.HistoryIndex = len(session.History) - 1
		} else {
			session.HistoryIndex = -1
		}
	}
	return session
}

func (ss *SessionStore) Save(session Session) error {
	if ss == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(ss.path), 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(session, "", "  ")
	if err != nil {
		return err
	}
	ss.mutex.Lock()
	defer ss.mutex.Unlock()
	return writeFileAtomic(ss.path, data, 0600)
}

// normalizeSession trims absurd input from the frontend (huge arrays).
func normalizeSession(session Session) Session {
	if len(session.History) > 200 {
		drop := len(session.History) - 200
		session.History = session.History[drop:]
		session.HistoryIndex -= drop
	}
	if session.HistoryIndex >= len(session.History) {
		session.HistoryIndex = len(session.History) - 1
	}
	if session.HistoryIndex < -1 {
		session.HistoryIndex = -1
	}
	for i := range session.History {
		session.History[i] = strings.TrimSpace(session.History[i])
	}
	return session
}
