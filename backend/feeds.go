package main

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxFeedPageSize  = 2 << 20
	feedFetchTimeout = 12 * time.Second
)

type feedEntry struct {
	URL        string `json:"url"`
	Title      string `json:"title"`
	Posted     int64  `json:"posted"`
	Discovered int64  `json:"discovered,omitempty"`
	IsHeading  bool   `json:"isHeading,omitempty"`
	IsTinylog  bool   `json:"isTinylog,omitempty"`
	Content    string `json:"content,omitempty"` // cached Gemini entry body
	BaseURL    string `json:"baseUrl,omitempty"` // final URL the body came from
}

type feedCache struct {
	URL        string      `json:"url"`
	Title      string      `json:"title,omitempty"`
	Type       string      `json:"type"`
	Entries    []feedEntry `json:"entries,omitempty"`
	FetchedAt  string      `json:"fetchedAt,omitempty"`
	LastError  string      `json:"lastError,omitempty"`
	SourceURL  string      `json:"sourceUrl,omitempty"`  // feed page final URL (headings/tinylog)
	SourceText string      `json:"sourceText,omitempty"` // feed page body (headings/tinylog)
}

type feedsCacheFile struct {
	Version  int                   `json:"version"`
	ReadURLs []string              `json:"readUrls,omitempty"`
	Feeds    map[string]*feedCache `json:"feeds"`
}

type feedSubscription struct {
	ID        uint32
	URL       string
	Title     string
	Type      string // gemini | headings | tinylog | autodetect
	IgnoreWeb bool
}

type FeedInfo struct {
	ID        uint32 `json:"id"`
	URL       string `json:"url"`
	Title     string `json:"title"`
	Type      string `json:"type"`
	Unread    int    `json:"unread"`
	Total     int    `json:"total"`
	FetchedAt string `json:"fetchedAt,omitempty"`
	Error     string `json:"error,omitempty"`
}

type FeedListResponse struct {
	Success     bool       `json:"success"`
	Feeds       []FeedInfo `json:"feeds"`
	TotalUnread int        `json:"totalUnread"`
	Refreshing  bool       `json:"refreshing"`
	Error       string     `json:"error,omitempty"`
}

type FeedEntryWire struct {
	URL       string `json:"url"`
	Title     string `json:"title"`
	Posted    int64  `json:"posted"`
	Unread    bool   `json:"unread"`
	IsHeading bool   `json:"isHeading,omitempty"`
	IsTinylog bool   `json:"isTinylog,omitempty"`
}

type FeedEntriesResponse struct {
	Success bool            `json:"success"`
	ID      uint32          `json:"id"`
	URL     string          `json:"url,omitempty"`
	Title   string          `json:"title,omitempty"`
	Type    string          `json:"type,omitempty"`
	Entries []FeedEntryWire `json:"entries"`
	Error   string          `json:"error,omitempty"`
}

type FeedEntryResponse struct {
	Success bool   `json:"success"`
	ID      uint32 `json:"id"`
	URL     string `json:"url,omitempty"`
	Title   string `json:"title,omitempty"`
	Content string `json:"content,omitempty"`
	BaseURL string `json:"baseUrl,omitempty"`
	Error   string `json:"error,omitempty"`
}

type FeedManager struct {
	backend    *GeminiBackend
	store      *BookmarkStore
	configDir  string
	mu         sync.Mutex
	refreshing atomic.Bool
}

func NewFeedManager(backend *GeminiBackend, store *BookmarkStore, configDir string) *FeedManager {
	return &FeedManager{backend: backend, store: store, configDir: configDir}
}

func (fm *FeedManager) cachePath() string {
	return filepath.Join(fm.configDir, "feeds.json")
}

func (fm *FeedManager) loadCacheLocked() feedsCacheFile {
	cf := feedsCacheFile{Version: 1, Feeds: map[string]*feedCache{}}
	data, err := os.ReadFile(fm.cachePath())
	if err != nil {
		return cf
	}
	if err := json.Unmarshal(data, &cf); err != nil {
		logError("feeds cache: %v", err)
		return feedsCacheFile{Version: 1, Feeds: map[string]*feedCache{}}
	}
	if cf.Feeds == nil {
		cf.Feeds = map[string]*feedCache{}
	}
	cf.Version = 1
	return cf
}

func (fm *FeedManager) saveCacheLocked(cf feedsCacheFile) error {
	cf.Version = 1
	if cf.Feeds == nil {
		cf.Feeds = map[string]*feedCache{}
	}
	data, err := json.MarshalIndent(cf, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(fm.cachePath(), data, 0600)
}

// subscriptions returns the Lagrange-style feed bookmarks.
func (fm *FeedManager) subscriptions() []feedSubscription {
	if fm.store == nil {
		return nil
	}
	records, _, _, _, err := fm.store.Snapshot()
	if err != nil {
		return nil
	}
	var subs []feedSubscription
	for _, rec := range records {
		if rec.URL == "" || !hasTag(rec.Tags, ".subscribed") || hasTag(rec.Tags, ".trash") {
			continue
		}
		typ := "gemini"
		if hasTag(rec.Tags, ".tinylog") {
			typ = "tinylog"
		} else if hasTag(rec.Tags, ".headings") {
			typ = "headings"
		} else if hasTag(rec.Tags, ".autodetect") {
			typ = "autodetect"
		}
		subs = append(subs, feedSubscription{
			ID:        rec.ID,
			URL:       rec.URL,
			Title:     rec.Title,
			Type:      typ,
			IgnoreWeb: hasTag(rec.Tags, ".ignoreweb"),
		})
	}
	sort.SliceStable(subs, func(i, j int) bool {
		return strings.ToLower(subs[i].Title) < strings.ToLower(subs[j].Title)
	})
	return subs
}

// visitedTimes reads the Lagrange visited list from the stored sync archive.
func (fm *FeedManager) visitedTimes() map[string]int64 {
	times := map[string]int64{}
	data, err := os.ReadFile(filepath.Join(fm.configDir, "sync", "archive", "visited.txt"))
	if err != nil {
		return times
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		when, err := strconv.ParseInt(fields[0], 10, 64)
		if err != nil {
			continue
		}
		u := strings.Join(fields[2:], " ")
		if when > times[u] {
			times[u] = when
		}
	}
	return times
}

// PendingReads returns the local read marks not yet folded into the synced
// visited.txt, with each entry's posted time for headings/tinylog URLs.
func (fm *FeedManager) PendingReads() []pendingRead {
	fm.mu.Lock()
	defer fm.mu.Unlock()
	cf := fm.loadCacheLocked()
	if len(cf.ReadURLs) == 0 {
		return nil
	}
	posted := map[string]int64{}
	for _, cache := range cf.Feeds {
		if cache == nil {
			continue
		}
		for _, e := range cache.Entries {
			if e.Posted > posted[e.URL] {
				posted[e.URL] = e.Posted
			}
		}
	}
	out := make([]pendingRead, 0, len(cf.ReadURLs))
	for _, u := range cf.ReadURLs {
		out = append(out, pendingRead{URL: u, Posted: posted[u]})
	}
	return out
}

// AcknowledgePendingReads removes only the marks that were successfully synced;
// reads recorded while the sync was running stay pending for the next sync.
func (fm *FeedManager) AcknowledgePendingReads(applied []pendingRead) {
	if len(applied) == 0 {
		return
	}
	done := make(map[string]bool, len(applied))
	for _, p := range applied {
		done[p.URL] = true
	}
	fm.mu.Lock()
	defer fm.mu.Unlock()
	cf := fm.loadCacheLocked()
	if len(cf.ReadURLs) == 0 {
		return
	}
	kept := make([]string, 0, len(cf.ReadURLs))
	for _, u := range cf.ReadURLs {
		if !done[u] {
			kept = append(kept, u)
		}
	}
	if len(kept) == len(cf.ReadURLs) {
		return
	}
	cf.ReadURLs = kept
	if err := fm.saveCacheLocked(cf); err != nil {
		logError("feeds cache: %v", err)
	}
}

func readSetOf(cf *feedsCacheFile) map[string]bool {
	set := make(map[string]bool, len(cf.ReadURLs))
	for _, u := range cf.ReadURLs {
		set[u] = true
	}
	return set
}

func entryUnread(entry feedEntry, visited map[string]int64, readSet map[string]bool) bool {
	if readSet[entry.URL] {
		return false
	}
	if idx := strings.IndexByte(entry.URL, '#'); idx >= 0 {
		base := entry.URL[:idx]
		vt := visited[base]
		return vt < entry.Posted
	}
	_, seen := visited[entry.URL]
	return !seen
}

func (fm *FeedManager) List() FeedListResponse {
	fm.mu.Lock()
	defer fm.mu.Unlock()
	cf := fm.loadCacheLocked()
	visited := fm.visitedTimes()
	readSet := readSetOf(&cf)
	resp := FeedListResponse{Success: true, Feeds: []FeedInfo{}, Refreshing: fm.refreshing.Load()}
	for _, sub := range fm.subscriptions() {
		info := FeedInfo{ID: sub.ID, URL: sub.URL, Title: sub.Title, Type: sub.Type}
		if cache, ok := cf.Feeds[strconv.FormatUint(uint64(sub.ID), 10)]; ok && cache != nil {
			info.Total = len(cache.Entries)
			info.FetchedAt = cache.FetchedAt
			info.Error = cache.LastError
			for _, e := range cache.Entries {
				if entryUnread(e, visited, readSet) {
					info.Unread++
				}
			}
		}
		resp.TotalUnread += info.Unread
		resp.Feeds = append(resp.Feeds, info)
	}
	return resp
}

func (fm *FeedManager) Entries(feedID uint32) FeedEntriesResponse {
	fm.mu.Lock()
	defer fm.mu.Unlock()
	resp := FeedEntriesResponse{Success: true, ID: feedID, Entries: []FeedEntryWire{}}
	var sub *feedSubscription
	for _, s := range fm.subscriptions() {
		if s.ID == feedID {
			cp := s
			sub = &cp
			break
		}
	}
	if sub == nil {
		resp.Error = "subscription not found"
		resp.Success = false
		return resp
	}
	resp.URL = sub.URL
	resp.Title = sub.Title
	resp.Type = sub.Type
	cf := fm.loadCacheLocked()
	visited := fm.visitedTimes()
	readSet := readSetOf(&cf)
	cache := cf.Feeds[strconv.FormatUint(uint64(feedID), 10)]
	if cache == nil {
		resp.Error = "not fetched yet"
		return resp
	}
	resp.Error = cache.LastError
	entries := make([]feedEntry, len(cache.Entries))
	copy(entries, cache.Entries)
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Posted > entries[j].Posted })
	for _, e := range entries {
		resp.Entries = append(resp.Entries, FeedEntryWire{
			URL:       e.URL,
			Title:     e.Title,
			Posted:    e.Posted,
			Unread:    entryUnread(e, visited, readSet),
			IsHeading: e.IsHeading,
			IsTinylog: e.IsTinylog,
		})
	}
	return resp
}

func (fm *FeedManager) MarkRead(feedID uint32, entryURL string, all bool) {
	fm.mu.Lock()
	defer fm.mu.Unlock()
	cf := fm.loadCacheLocked()
	readSet := readSetOf(&cf)
	if all {
		if cache := cf.Feeds[strconv.FormatUint(uint64(feedID), 10)]; cache != nil {
			for _, e := range cache.Entries {
				readSet[e.URL] = true
			}
		}
	} else if entryURL != "" {
		readSet[entryURL] = true
	}
	cf.ReadURLs = cf.ReadURLs[:0]
	for u := range readSet {
		cf.ReadURLs = append(cf.ReadURLs, u)
	}
	sort.Strings(cf.ReadURLs)
	if err := fm.saveCacheLocked(cf); err != nil {
		logError("feeds cache: %v", err)
	}
}

func (fm *FeedManager) Refresh() {
	if !fm.refreshing.CompareAndSwap(false, true) {
		return
	}
	defer fm.refreshing.Store(false)
	subs := fm.subscriptions()
	fm.mu.Lock()
	cf := fm.loadCacheLocked()
	old := map[string]*feedCache{}
	for k, v := range cf.Feeds {
		old[k] = v
	}
	fm.mu.Unlock()

	type result struct {
		sub        feedSubscription
		typeSet    string
		entries    []feedEntry
		sourceURL  string
		sourceText string
		err        error
	}
	results := make(chan result, len(subs))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, sub := range subs {
		wg.Add(1)
		go func(sub feedSubscription) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res := result{sub: sub, typeSet: sub.Type}
			entries, typeSet, sourceURL, sourceText, err := fm.fetchAndParse(sub, old[strconv.FormatUint(uint64(sub.ID), 10)])
			if err != nil {
				res.err = err
			} else {
				res.entries = entries
				res.typeSet = typeSet
				res.sourceURL = sourceURL
				res.sourceText = sourceText
			}
			results <- res
		}(sub)
	}
	wg.Wait()
	close(results)
	now := time.Now().UTC().Format(time.RFC3339)
	fm.mu.Lock()
	defer fm.mu.Unlock()
	cf = fm.loadCacheLocked()
	fresh := map[string]*feedCache{}
	for res := range results {
		key := strconv.FormatUint(uint64(res.sub.ID), 10)
		cache := old[key]
		if cache == nil {
			cache = &feedCache{URL: res.sub.URL, Title: res.sub.Title, Type: res.typeSet, Entries: []feedEntry{}}
		}
		cache.URL = res.sub.URL
		cache.Title = res.sub.Title
		if res.err != nil {
			cache.LastError = friendlyFeedError(res.err)
		} else {
			cache.Entries = res.entries
			cache.Type = res.typeSet
			cache.LastError = ""
			cache.FetchedAt = now
			cache.SourceURL = res.sourceURL
			cache.SourceText = res.sourceText
		}
		fresh[key] = cache
	}
	cf.Feeds = fresh
	if err := fm.saveCacheLocked(cf); err != nil {
		logError("feeds cache: %v", err)
	}
}

func (fm *FeedManager) fetchAndParse(sub feedSubscription, old *feedCache) (entries []feedEntry, typeSet, sourceURL, sourceText string, err error) {
	finalURL, meta, body, err := fm.backend.fetchGeminiRaw(sub.URL)
	if err != nil {
		return nil, sub.Type, "", "", err
	}
	if !strings.HasPrefix(meta, "text/gemini") && !strings.HasPrefix(meta, "text/plain") {
		return nil, sub.Type, "", "", fmt.Errorf("unexpected content type: %s", meta)
	}
	typ := sub.Type
	var parsed []feedEntry
	switch typ {
	case "autodetect":
		parsed = parseTinylogFeed(finalURL, body, old)
		if len(parsed) > 0 {
			typ = "tinylog"
		} else {
			typ = "gemini"
			parsed = parseGeminiFeed(finalURL, body, sub.IgnoreWeb, old)
		}
	case "tinylog":
		parsed = parseTinylogFeed(finalURL, body, old)
	case "headings":
		parsed = parseHeadingsFeed(finalURL, body, old)
	default:
		typ = "gemini"
		parsed = parseGeminiFeed(finalURL, body, sub.IgnoreWeb, old)
	}
	if typ == "headings" || typ == "tinylog" {
		sourceURL = finalURL
		sourceText = string(body)
	}
	return mergeFeedEntries(parsed, old), typ, sourceURL, sourceText, nil
}

func mergeFeedEntries(parsed []feedEntry, old *feedCache) []feedEntry {
	oldByURL := map[string]feedEntry{}
	if old != nil {
		for _, e := range old.Entries {
			oldByURL[e.URL] = e
		}
	}
	now := time.Now().Unix()
	for i := range parsed {
		prev, ok := oldByURL[parsed[i].URL]
		if ok {
			if parsed[i].Posted == 0 {
				parsed[i].Posted = prev.Posted
			}
			parsed[i].Discovered = prev.Discovered
			parsed[i].Content = prev.Content
			parsed[i].BaseURL = prev.BaseURL
		} else {
			if parsed[i].Posted == 0 {
				parsed[i].Posted = now
			}
			parsed[i].Discovered = now
		}
	}
	return parsed
}

var geminiFeedLinkPattern = regexp.MustCompile(`^=>\s*(\S+)\s+(\d{4}-\d{2}-\d{2})([^0-9].*)$`)

func trimFeedTitle(t string) string {
	t = strings.TrimSpace(t)
	t = strings.TrimLeft(t, " \t-–—:.,;!?()[]{}<>*|")
	return strings.TrimSpace(t)
}

func parseGeminiFeed(pageURL string, body []byte, ignoreWeb bool, old *feedCache) []feedEntry {
	base, err := url.Parse(pageURL)
	if err != nil {
		return nil
	}
	var entries []feedEntry
	seen := map[string]bool{}
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	for _, line := range lines {
		m := geminiFeedLinkPattern.FindStringSubmatch(strings.TrimRight(line, " \t"))
		if m == nil {
			continue
		}
		link := m[1]
		abs := link
		if ref, err := url.Parse(link); err == nil {
			abs = base.ResolveReference(ref).String()
		}
		if ignoreWeb && (strings.HasPrefix(strings.ToLower(abs), "http://") || strings.HasPrefix(strings.ToLower(abs), "https://")) {
			continue
		}
		if seen[abs] {
			continue
		}
		seen[abs] = true
		day, err := time.Parse("2006-01-02", m[2])
		if err != nil {
			continue
		}
		title := trimFeedTitle(m[3])
		if title == "" {
			title = abs
		}
		entries = append(entries, feedEntry{
			URL:    abs,
			Title:  title,
			Posted: time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, time.UTC).Unix(),
		})
	}
	return entries
}

func encodeFragment(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

func parseHeadingsFeed(pageURL string, body []byte, old *feedCache) []feedEntry {
	base := strings.SplitN(pageURL, "#", 2)[0]
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	isPre := false
	var entries []feedEntry
	seen := map[string]bool{}
	oldByURL := map[string]int64{}
	now := time.Now().Unix()
	if old != nil {
		for _, e := range old.Entries {
			oldByURL[e.URL] = e.Posted
		}
	}
	for _, raw := range lines {
		line := strings.TrimRight(raw, " \t")
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), "```") {
			isPre = !isPre
			continue
		}
		if isPre || !strings.HasPrefix(line, "#") {
			continue
		}
		title := trimFeedTitle(strings.TrimLeft(line, "#"))
		if title == "" {
			continue
		}
		entryURL := base + "#" + encodeFragment(title)
		if seen[entryURL] {
			continue
		}
		seen[entryURL] = true
		posted := oldByURL[entryURL]
		if posted == 0 {
			posted = now
		}
		entries = append(entries, feedEntry{URL: entryURL, Title: title, Posted: posted, IsHeading: true})
	}
	return entries
}

var tinylogDatePattern = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})(?:[T ](\d{2}):(\d{2})(?::(\d{2}))?)?`)

func parseTinylogFeed(pageURL string, body []byte, old *feedCache) []feedEntry {
	base := strings.SplitN(pageURL, "#", 2)[0]
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	isPre := false
	type rawEntry struct {
		heading string
		lines   []string
		when    time.Time
		valid   bool
	}
	var raws []rawEntry
	var cur *rawEntry
	for _, raw := range lines {
		line := strings.TrimRight(raw, " \t")
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			isPre = !isPre
			if cur != nil {
				cur.lines = append(cur.lines, line)
			}
			continue
		}
		if !isPre && strings.HasPrefix(t, "##") && !strings.HasPrefix(t, "###") {
			heading := strings.TrimSpace(strings.TrimPrefix(t, "##"))
			m := tinylogDatePattern.FindStringSubmatch(heading)
			re := rawEntry{heading: heading}
			if m != nil {
				re.valid = true
				y, _ := strconv.Atoi(m[1])
				mo, _ := strconv.Atoi(m[2])
				d, _ := strconv.Atoi(m[3])
				hh, mm, ss := 0, 0, 0
				if m[4] != "" {
					hh, _ = strconv.Atoi(m[4])
					mm, _ = strconv.Atoi(m[5])
				}
				if m[6] != "" {
					ss, _ = strconv.Atoi(m[6])
				}
				re.when = time.Date(y, time.Month(mo), d, hh, mm, ss, 0, time.UTC)
			}
			raws = append(raws, re)
			cur = &raws[len(raws)-1]
			continue
		}
		if cur != nil {
			cur.lines = append(cur.lines, line)
		}
	}
	oldByURL := map[string]int64{}
	if old != nil {
		for _, e := range old.Entries {
			oldByURL[e.URL] = e.Posted
		}
	}
	var entries []feedEntry
	now := time.Now().Unix()
	for _, re := range raws {
		if !re.valid {
			continue
		}
		title := strings.TrimSpace(tinylogDatePattern.ReplaceAllString(re.heading, ""))
		if title == "" {
			for _, l := range re.lines {
				t := trimFeedTitle(l)
				if t != "" && !strings.HasPrefix(t, "=>") {
					title = t
					break
				}
			}
		}
		if title == "" {
			title = re.heading
		}
		if len([]rune(title)) > 140 {
			title = string([]rune(title)[:139]) + "…"
		}
		entryURL := base + "#" + encodeFragment(re.heading)
		posted := re.when.Unix()
		if posted == 0 || oldByURL[entryURL] != 0 {
			if oldByURL[entryURL] != 0 {
				posted = oldByURL[entryURL]
			} else if posted == 0 {
				posted = now
			}
		}
		entries = append(entries, feedEntry{URL: entryURL, Title: title, Posted: posted, IsTinylog: true})
	}
	return entries
}

// ---- raw Gemini fetch for feed pages ----------------------------------------

func (b *GeminiBackend) fetchGeminiRaw(rawURL string) (finalURL, meta string, body []byte, err error) {
	current := rawURL
	for redirect := 0; redirect < 5; redirect++ {
		parsed, err := url.Parse(current)
		if err != nil || parsed.Scheme != "gemini" || parsed.Hostname() == "" {
			return "", "", nil, fmt.Errorf("not a gemini URL: %s", current)
		}
		host := parsed.Hostname()
		var certs []tls.Certificate
		if fp, err := b.certificateManager.GetCertificateForDomain(host); err == nil && fp != "" {
			if cert, err := b.loadCertificateByFingerprint(fp); err == nil {
				certs = []tls.Certificate{cert}
			}
		}
		cfg := &tls.Config{
			InsecureSkipVerify: true,
			ServerName:         host,
			NextProtos:         []string{"gemini"},
			Certificates:       certs,
		}
		dialer := &net.Dialer{Timeout: feedFetchTimeout}
		conn, err := tls.DialWithDialer(dialer, "tcp", geminiTargetHost(parsed), cfg)
		if err != nil {
			return "", "", nil, err
		}
		_ = conn.SetDeadline(time.Now().Add(feedFetchTimeout))
		if len(conn.ConnectionState().PeerCertificates) > 0 {
			cert := conn.ConnectionState().PeerCertificates[0]
			sum := sha256.Sum256(cert.Raw)
			if err := b.verifyCertificate(host, hex.EncodeToString(sum[:]), cert, b.isBypassedURL(current)); err != nil {
				conn.Close()
				return "", "", nil, err
			}
		}
		req := current
		if idx := strings.IndexByte(req, '#'); idx >= 0 {
			req = req[:idx]
		}
		if _, err := conn.Write([]byte(req + "\r\n")); err != nil {
			conn.Close()
			return "", "", nil, err
		}
		buf := make([]byte, 0, 512)
		tmp := make([]byte, 1)
		for len(buf) < 1024 {
			n, err := conn.Read(tmp)
			if err != nil || n == 0 {
				conn.Close()
				return "", "", nil, fmt.Errorf("failed to read response header")
			}
			if tmp[0] == '\n' {
				break
			}
			buf = append(buf, tmp[0])
		}
		line := strings.TrimRight(string(buf), "\r")
		if len(line) < 2 {
			conn.Close()
			return "", "", nil, fmt.Errorf("malformed response")
		}
		status, err := strconv.Atoi(line[:2])
		if err != nil {
			conn.Close()
			return "", "", nil, fmt.Errorf("malformed response status")
		}
		m := ""
		if len(line) > 3 {
			m = strings.TrimSpace(line[3:])
		}
		if status >= 30 && status < 40 {
			conn.Close()
			ref, err := url.Parse(m)
			if err != nil {
				return "", "", nil, fmt.Errorf("bad redirect")
			}
			base, _ := url.Parse(current)
			current = base.ResolveReference(ref).String()
			continue
		}
		if status >= 20 && status < 30 {
			data, err := io.ReadAll(io.LimitReader(conn, maxFeedPageSize+1))
			conn.Close()
			if err != nil {
				return "", "", nil, err
			}
			if len(data) > maxFeedPageSize {
				return "", "", nil, fmt.Errorf("feed page too large")
			}
			return current, m, data, nil
		}
		conn.Close()
		return "", "", nil, fmt.Errorf("gemini status %d %s", status, m)
	}
	return "", "", nil, fmt.Errorf("too many redirects")
}

// ---- entry reading (Lagrange-style in-feed reader) ---------------------------

var gemtextLinkLine = regexp.MustCompile(`^(\s*)=>\s*(\S+)(.*)$`)

func resolveGemtextLinks(section, baseURL string) string {
	base, err := url.Parse(baseURL)
	if err != nil {
		return section
	}
	lines := strings.Split(section, "\n")
	isPre := false
	for i, raw := range lines {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "```") {
			isPre = !isPre
			continue
		}
		if isPre {
			continue
		}
		m := gemtextLinkLine.FindStringSubmatch(strings.TrimRight(raw, " \t"))
		if m == nil {
			continue
		}
		target := m[2]
		if strings.HasPrefix(strings.ToLower(target), "local:") {
			continue
		}
		ref, err := url.Parse(target)
		if err != nil {
			continue
		}
		lines[i] = m[1] + "=> " + base.ResolveReference(ref).String() + m[3]
	}
	return strings.Join(lines, "\n")
}

func headingLevel(line string) int {
	lvl := 0
	for lvl < len(line) && line[lvl] == '#' {
		lvl++
	}
	return lvl
}

func extractHeadingSection(body []byte, title, feedURL string) (string, error) {
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	isPre := false
	start := -1
	startLevel := 0
	for i, raw := range lines {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "```") {
			isPre = !isPre
			continue
		}
		if isPre || !strings.HasPrefix(raw, "#") {
			continue
		}
		lvl := headingLevel(raw)
		if start < 0 {
			if trimFeedTitle(strings.TrimLeft(raw, "#")) == title {
				start = i
				startLevel = lvl
			}
			continue
		}
		if lvl <= startLevel {
			return resolveGemtextLinks(strings.Join(lines[start:i], "\n"), feedURL), nil
		}
	}
	if start >= 0 {
		return resolveGemtextLinks(strings.Join(lines[start:], "\n"), feedURL), nil
	}
	return "", fmt.Errorf("entry not found in the feed; refresh the feed")
}

func extractTinylogSection(body []byte, heading, feedURL string) (string, error) {
	lines := strings.Split(strings.ReplaceAll(string(body), "\r\n", "\n"), "\n")
	isPre := false
	start := -1
	for i, raw := range lines {
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "```") {
			isPre = !isPre
			continue
		}
		if isPre || !strings.HasPrefix(t, "##") || strings.HasPrefix(t, "###") {
			continue
		}
		h := strings.TrimSpace(strings.TrimPrefix(t, "##"))
		if start < 0 {
			if h == heading {
				start = i
			}
			continue
		}
		return resolveGemtextLinks(strings.Join(lines[start:i], "\n"), feedURL), nil
	}
	if start >= 0 {
		return resolveGemtextLinks(strings.Join(lines[start:], "\n"), feedURL), nil
	}
	return "", fmt.Errorf("entry not found in the feed; refresh the feed")
}

func entryFragment(entryURL string) string {
	if u, err := url.Parse(entryURL); err == nil {
		return u.Fragment
	}
	return ""
}

// FetchEntryContent returns the gemtext to read for one entry inside the
// Feeds page and marks the entry read. Headings and tinylog entries come from
// the feed page's stored source text; Gemini feed entries fetch their own URL
// and cache the body for later reads.
func (fm *FeedManager) FetchEntryContent(feedID uint32, entryURL string) FeedEntryResponse {
	resp := FeedEntryResponse{ID: feedID, URL: entryURL}
	var sub *feedSubscription
	for _, s := range fm.subscriptions() {
		if s.ID == feedID {
			cp := s
			sub = &cp
			break
		}
	}
	if sub == nil {
		resp.Error = "subscription not found"
		return resp
	}
	key := strconv.FormatUint(uint64(feedID), 10)
	fm.mu.Lock()
	cf := fm.loadCacheLocked()
	cache := cf.Feeds[key]
	var entry feedEntry
	found := false
	sourceURL, sourceText, feedURL := "", "", sub.URL
	if cache != nil {
		feedURL = cache.URL
		sourceURL = cache.SourceURL
		sourceText = cache.SourceText
		for _, e := range cache.Entries {
			if e.URL == entryURL {
				entry = e
				found = true
				break
			}
		}
	}
	fm.mu.Unlock()
	if cache == nil || !found {
		resp.Error = "entry not found; refresh the feed"
		return resp
	}
	resp.Title = entry.Title
	var content, baseURL string
	var err error
	if entry.IsHeading || entry.IsTinylog {
		base := sourceURL
		if base == "" {
			base = feedURL
		}
		if sourceText == "" {
			finalURL, meta, body, ferr := fm.backend.fetchGeminiRaw(sub.URL)
			if ferr != nil {
				resp.Error = friendlyFeedError(ferr)
				return resp
			}
			if !strings.HasPrefix(meta, "text/gemini") && !strings.HasPrefix(meta, "text/plain") {
				resp.Error = "Not a text/gemini page"
				return resp
			}
			if finalURL != "" {
				base = finalURL
			}
			sourceText = string(body)
		}
		if entry.IsTinylog {
			content, err = extractTinylogSection([]byte(sourceText), entryFragment(entryURL), base)
		} else {
			content, err = extractHeadingSection([]byte(sourceText), entry.Title, base)
		}
		baseURL = base
	} else {
		lower := strings.ToLower(entryURL)
		if !strings.HasPrefix(lower, "gemini://") {
			resp.Error = "Open this entry in the browser"
			return resp
		}
		if entry.Content != "" {
			content = entry.Content
			baseURL = entry.BaseURL
			if baseURL == "" {
				baseURL = entry.URL
			}
		} else {
			finalURL, meta, body, ferr := fm.backend.fetchGeminiRaw(entry.URL)
			if ferr != nil {
				resp.Error = friendlyFeedError(ferr)
				return resp
			}
			if !strings.HasPrefix(meta, "text/gemini") && !strings.HasPrefix(meta, "text/plain") {
				resp.Error = "Not a text/gemini page"
				return resp
			}
			content = string(body)
			baseURL = finalURL
			if baseURL == "" {
				baseURL = entry.URL
			}
		}
	}
	if err != nil {
		resp.Error = err.Error()
		return resp
	}
	// Opening an entry marks it read and caches fetched Gemini entry bodies.
	fm.mu.Lock()
	cf2 := fm.loadCacheLocked()
	readSet := readSetOf(&cf2)
	readSet[entryURL] = true
	cf2.ReadURLs = cf2.ReadURLs[:0]
	for u := range readSet {
		cf2.ReadURLs = append(cf2.ReadURLs, u)
	}
	sort.Strings(cf2.ReadURLs)
	if cache2 := cf2.Feeds[key]; cache2 != nil {
		for i := range cache2.Entries {
			if cache2.Entries[i].URL == entryURL {
				if !entry.IsHeading && !entry.IsTinylog {
					cache2.Entries[i].Content = content
					cache2.Entries[i].BaseURL = baseURL
				}
				break
			}
		}
	}
	if serr := fm.saveCacheLocked(cf2); serr != nil {
		logError("feeds cache: %v", serr)
	}
	fm.mu.Unlock()
	resp.Success = true
	resp.Content = content
	resp.BaseURL = baseURL
	resp.Title = entry.Title
	return resp
}

// ---- frontend handlers -------------------------------------------------------

func sendFeedsResponse(replier *BackendReplier, resp FeedListResponse) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	if err := replier.SendMessage(FEEDS_RESPONSE, string(data)); err != nil {
		logError("%v", err)
	}
}

func sendFeedEntriesResponse(replier *BackendReplier, resp FeedEntriesResponse) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	if err := replier.SendMessage(FEED_ENTRIES_RESPONSE, string(data)); err != nil {
		logError("%v", err)
	}
}

func (b *GeminiBackend) handleFeedsGet(replier *BackendReplier) {
	if b.feeds == nil {
		sendFeedsResponse(replier, FeedListResponse{Success: true, Feeds: []FeedInfo{}})
		return
	}
	sendFeedsResponse(replier, b.feeds.List())
}

func (b *GeminiBackend) handleFeedsRefresh(replier *BackendReplier) {
	if b.feeds == nil {
		return
	}
	b.feeds.Refresh()
	sendFeedsResponse(replier, b.feeds.List())
}

func (b *GeminiBackend) handleFeedEntriesGet(replier *BackendReplier, content string) {
	if b.feeds == nil {
		return
	}
	var req struct {
		ID uint32 `json:"id"`
	}
	if err := json.Unmarshal([]byte(content), &req); err != nil {
		return
	}
	sendFeedEntriesResponse(replier, b.feeds.Entries(req.ID))
}

func (b *GeminiBackend) handleFeedMarkRead(replier *BackendReplier, content string) {
	if b.feeds == nil {
		return
	}
	var req struct {
		ID  uint32 `json:"id"`
		URL string `json:"url"`
		All bool   `json:"all"`
	}
	if err := json.Unmarshal([]byte(content), &req); err != nil {
		return
	}
	b.feeds.MarkRead(req.ID, req.URL, req.All)
	sendFeedEntriesResponse(replier, b.feeds.Entries(req.ID))
	sendFeedsResponse(replier, b.feeds.List())
}

// friendlyFeedError maps Go network/TLS errors to a short user-facing line;
// raw errors expose resolver addresses and long URLs across the UI.
func friendlyFeedError(err error) string {
	if err == nil {
		return ""
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "no such host"), strings.Contains(msg, "connection refused"),
		strings.Contains(msg, "network is unreachable"), strings.Contains(msg, "timeout"),
		strings.Contains(msg, "no route to host"), strings.Contains(msg, "connection reset"):
		return "Can't reach feed"
	case strings.Contains(msg, "unexpected content type"):
		return "Not a text/gemini page"
	case strings.Contains(msg, "certificate"):
		return "Certificate error"
	case strings.Contains(msg, "too large"):
		return "Feed page too large"
	case strings.Contains(msg, "redirect"):
		return "Too many redirects"
	case strings.Contains(msg, "gemini status 10"), strings.Contains(msg, "gemini status 11"):
		return "This entry asks for input. Open it in the browser."
	case strings.Contains(msg, "gemini status"):
		return "Feed server returned an error"
	default:
		return "Feed fetch failed"
	}
}

func sendFeedEntryResponse(replier *BackendReplier, resp FeedEntryResponse) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	if err := replier.SendMessage(FEED_ENTRY_RESPONSE, string(data)); err != nil {
		logError("%v", err)
	}
}

func (b *GeminiBackend) handleFeedEntryGet(replier *BackendReplier, content string) {
	if b.feeds == nil {
		return
	}
	var req struct {
		ID  uint32 `json:"id"`
		URL string `json:"url"`
	}
	if err := json.Unmarshal([]byte(content), &req); err != nil || req.URL == "" {
		return
	}
	resp := b.feeds.FetchEntryContent(req.ID, req.URL)
	sendFeedEntryResponse(replier, resp)
}
