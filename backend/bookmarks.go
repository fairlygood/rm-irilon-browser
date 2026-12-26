package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// BookmarkRecord is a bookmark in a Lagrange-compatible shape. The Lagrange
// sync archive stores bookmarks as numeric-ID records with these fields and
// folders are records with an empty URL arranged by parent/order. Keeping the
// shape means synced data round-trips without losing folders/tags/notes, even
// though the current UI only shows title and URL.
type BookmarkRecord struct {
	ID          uint32 `json:"id"`
	URL         string `json:"url"`
	Title       string `json:"title"`
	Tags        string `json:"tags,omitempty"`
	Icon        int64  `json:"icon,omitempty"`
	Created     int64  `json:"created,omitempty"`
	OriginalURL string `json:"originalUrl,omitempty"`
	Notes       string `json:"notes,omitempty"`
	Identity    string `json:"identity,omitempty"`
	Parent      uint32 `json:"parent,omitempty"`
	Order       int32  `json:"order,omitempty"`
	// Source is "local" for bookmarks added in irilon and "sync" for records
	// imported from the sync server. Pull-only sync replaces "sync" records
	// while leaving local bookmarks alone.
	Source string `json:"source,omitempty"`
}

const (
	bookmarkSourceLocal = "local"
	bookmarkSourceSync  = "sync"
)

type bookmarksFile struct {
	Format        int    `json:"format"`
	MaxBookmarkID uint32 `json:"maxBookmarkId"`
	RecentFolder  uint32 `json:"recentFolder,omitempty"`
	// Modified is Unix seconds of the last local change; used to resolve
	// same-field edit conflicts against the remote sync archive timestamp.
	Modified  int64            `json:"modified,omitempty"`
	Bookmarks []BookmarkRecord `json:"bookmarks"`
}

// BookmarkStore owns bookmarks.json. Bookmarks used to live inside
// settings.json; keeping them in their own validated file gives the sync
// client a stable schema (numeric IDs, Lagrange fields, maxBookmarkId)
// without risking the rest of the settings on a sync import.
type BookmarkStore struct {
	path    string
	mutex   sync.Mutex
	corrupt bool
}

const bookmarkFileFormat = 1

// NewBookmarkStore opens (or creates) bookmarks.json in configDir. On first
// run the bookmarks in settings.json are migrated across and removed from
// settings so there is a single source of truth.
func NewBookmarkStore(configDir string, settingsManager *SettingsManager) (*BookmarkStore, error) {
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create config directory: %v", err)
	}
	store := &BookmarkStore{path: filepath.Join(configDir, "bookmarks.json")}
	if _, err := os.Stat(store.path); err == nil {
		// Validate the existing file; a corrupt store is moved aside and
		// replaced with an empty one rather than bricking the app.
		if _, err := store.loadLocked(); err != nil {
			backupCorruptFile(store.path)
			if err := store.saveLocked(bookmarksFile{Format: bookmarkFileFormat, Bookmarks: []BookmarkRecord{}}); err != nil {
				return nil, err
			}
			store.corrupt = true
		}
		return store, nil
	}
	initial := bookmarksFile{Format: bookmarkFileFormat, Bookmarks: []BookmarkRecord{}}
	// Migrate the old bookmarks array out of settings.json.
	if settingsManager != nil {
		if settings, err := settingsManager.LoadSettings(); err == nil && len(settings.Bookmarks) > 0 {
			var maxID uint32
			now := time.Now().Unix()
			for i, bm := range settings.Bookmarks {
				created := now
				if t, err := time.Parse(time.RFC3339, bm.DateAdded); err == nil {
					created = t.Unix()
				}
				maxID++
				initial.Bookmarks = append(initial.Bookmarks, BookmarkRecord{
					ID:      maxID,
					URL:     bm.URL,
					Title:   bm.Title,
					Created: created,
					Order:   int32(i + 1),
					Source:  bookmarkSourceLocal,
				})
			}
			initial.MaxBookmarkID = maxID
			// Only clear the settings copy after bookmarks.json is safely written.
			if err := store.saveLocked(initial); err != nil {
				return nil, err
			}
			settings.Bookmarks = []Bookmark{}
			if err := settingsManager.SaveSettings(settings); err != nil {
				logError("bookmark migration: failed to clear settings bookmarks: %v", err)
			}
			return store, nil
		}
	}
	if err := store.saveLocked(initial); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *BookmarkStore) loadLocked() (bookmarksFile, error) {
	var bf bookmarksFile
	data, err := os.ReadFile(s.path)
	if err != nil {
		return bf, err
	}
	if err := json.Unmarshal(data, &bf); err != nil {
		return bf, fmt.Errorf("failed to parse bookmarks file: %v", err)
	}
	if bf.Format != bookmarkFileFormat {
		return bf, fmt.Errorf("unsupported bookmarks format %d", bf.Format)
	}
	if bf.Bookmarks == nil {
		bf.Bookmarks = []BookmarkRecord{}
	}
	return bf, nil
}

func (s *BookmarkStore) saveLocked(bf bookmarksFile) error {
	bf.Format = bookmarkFileFormat
	if bf.Bookmarks == nil {
		bf.Bookmarks = []BookmarkRecord{}
	}
	data, err := json.MarshalIndent(bf, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal bookmarks: %v", err)
	}
	if err := writeFileAtomic(s.path, data, 0600); err != nil {
		return fmt.Errorf("failed to write bookmarks file: %v", err)
	}
	return nil
}

// wireBookmarks converts stored records to the frontend shape, including
// folder records (empty URL, IsFolder=true) so the bookmarks page can build
// an expandable tree. Parent/Order are included for that tree.
func hasTrashTag(tags string) bool {
	for _, tag := range strings.Fields(tags) {
		if tag == ".trash" {
			return true
		}
	}
	return false
}

// wireBookmarks converts stored records to the frontend shape, including
// folder records (empty URL, IsFolder=true) so the bookmarks page can build
// an expandable tree. Records in Lagrange's trash (.trash tag, or children of
// a trashed folder) are kept in the store but hidden from the UI list.
func hiddenBookmarkIDs(records []BookmarkRecord) map[uint32]bool {
	byID := make(map[uint32]BookmarkRecord, len(records))
	for _, rec := range records {
		byID[rec.ID] = rec
	}
	hidden := make(map[uint32]bool)
	for _, rec := range records {
		if hasTrashTag(rec.Tags) {
			hidden[rec.ID] = true
		}
	}
	// A record whose ancestor is trashed is hidden too.
	for _, rec := range records {
		if hidden[rec.ID] {
			continue
		}
		cur := rec
		for steps := 0; cur.Parent != 0 && steps <= len(records); steps++ {
			if hidden[cur.Parent] {
				hidden[rec.ID] = true
				break
			}
			parent, ok := byID[cur.Parent]
			if !ok {
				break
			}
			cur = parent
		}
	}
	return hidden
}

func wireBookmarks(records []BookmarkRecord) []Bookmark {
	hidden := hiddenBookmarkIDs(records)
	out := make([]Bookmark, 0, len(records))
	for _, rec := range records {
		if hidden[rec.ID] {
			continue
		}
		date := ""
		if rec.Created > 0 {
			date = time.Unix(rec.Created, 0).UTC().Format(time.RFC3339)
		}
		out = append(out, Bookmark{
			ID:        rec.ID,
			Parent:    rec.Parent,
			Order:     rec.Order,
			Title:     rec.Title,
			URL:       rec.URL,
			DateAdded: date,
			IsFolder:  rec.URL == "",
			Tags:      rec.Tags,
		})
	}
	return out
}

// Snapshot returns a copy of the stored records plus the sync metadata
// (maxBookmarkId, recentFolder, local modified time) for the merge step.
func (s *BookmarkStore) Snapshot() ([]BookmarkRecord, uint32, uint32, int64, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	bf, err := s.loadLocked()
	if err != nil {
		return nil, 0, 0, 0, err
	}
	recs := make([]BookmarkRecord, len(bf.Bookmarks))
	copy(recs, bf.Bookmarks)
	return recs, bf.MaxBookmarkID, bf.RecentFolder, bf.Modified, nil
}

// List returns all bookmarks in the frontend's display shape.
func (s *BookmarkStore) List() ([]Bookmark, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	bf, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	return wireBookmarks(bf.Bookmarks), nil
}

// Add stores a new local bookmark, unless the URL already exists.
func (s *BookmarkStore) Add(title, rawURL string) ([]Bookmark, error) {
	if rawURL == "" {
		return nil, fmt.Errorf("URL is required")
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	bf, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	hidden := hiddenBookmarkIDs(bf.Bookmarks)
	for i := range bf.Bookmarks {
		rec := &bf.Bookmarks[i]
		if rec.URL != rawURL {
			continue
		}
		if !hidden[rec.ID] {
			return nil, fmt.Errorf("bookmark already exists for URL: %s", rawURL)
		}
		// A deleted (trashed) record still occupies the URL. Bookmarking the
		// page again restores that record instead of leaving it hidden and
		// failing with "already exists".
		kept := make([]string, 0, 4)
		for _, tag := range strings.Fields(rec.Tags) {
			if tag != ".trash" {
				kept = append(kept, tag)
			}
		}
		rec.Tags = strings.Join(kept, " ")
		if rec.Parent != 0 && hidden[rec.Parent] {
			rec.Parent = 0
		}
		if t := strings.TrimSpace(title); t != "" {
			rec.Title = t
		}
		bf.Modified = time.Now().Unix()
		if err := s.saveLocked(bf); err != nil {
			return nil, err
		}
		return wireBookmarks(bf.Bookmarks), nil
	}
	nextID := bf.MaxBookmarkID + 1
	for _, rec := range bf.Bookmarks {
		if rec.ID >= nextID {
			nextID = rec.ID + 1
		}
	}
	var maxOrder int32
	for _, rec := range bf.Bookmarks {
		if rec.Parent == 0 && rec.Order > maxOrder {
			maxOrder = rec.Order
		}
	}
	bf.Bookmarks = append(bf.Bookmarks, BookmarkRecord{
		ID:      nextID,
		URL:     rawURL,
		Title:   title,
		Created: time.Now().Unix(),
		Order:   maxOrder + 1,
		Source:  bookmarkSourceLocal,
	})
	bf.MaxBookmarkID = nextID
	bf.Modified = time.Now().Unix()
	if err := s.saveLocked(bf); err != nil {
		return nil, err
	}
	return wireBookmarks(bf.Bookmarks), nil
}

// RemoveByURL deletes every bookmark (local or synced) with the URL.
func (s *BookmarkStore) RemoveByURL(rawURL string) ([]Bookmark, error) {
	if rawURL == "" {
		return nil, fmt.Errorf("URL parameter is required")
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	bf, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	kept := make([]BookmarkRecord, 0, len(bf.Bookmarks))
	for _, rec := range bf.Bookmarks {
		if rec.URL == rawURL {
			continue
		}
		kept = append(kept, rec)
	}
	bf.Bookmarks = kept
	bf.Modified = time.Now().Unix()
	if err := s.saveLocked(bf); err != nil {
		return nil, err
	}
	return wireBookmarks(bf.Bookmarks), nil
}

// hasTag reports whether tags contains the exact whitespace-delimited tag.
func hasTag(tags, want string) bool {
	for _, tag := range strings.Fields(tags) {
		if tag == want {
			return true
		}
	}
	return false
}

// feedTagFlags are Lagrange's subscription tags.
var feedTagFlags = []string{".subscribed", ".headings", ".tinylog", ".autodetect", ".ignoreweb"}

// SetSubscription tags a bookmark as a Lagrange-style feed subscription
// (creating the bookmark if missing). feedType is "gemini" (dated links),
// "headings" (gemlog headings) or "tinylog". Existing other tags are kept.
func (s *BookmarkStore) SetSubscription(rawURL, title, feedType string, ignoreWeb bool) ([]Bookmark, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, fmt.Errorf("URL is required")
	}
	if feedType != "headings" && feedType != "tinylog" {
		feedType = "gemini"
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	bf, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	tagsFor := func(existing string) string {
		keep := make([]string, 0, 4)
		for _, tag := range strings.Fields(existing) {
			skip := false
			for _, flag := range feedTagFlags {
				if tag == flag {
					skip = true
					break
				}
			}
			if !skip {
				keep = append(keep, tag)
			}
		}
		keep = append(keep, ".subscribed")
		if feedType == "headings" {
			keep = append(keep, ".headings")
		} else if feedType == "tinylog" {
			keep = append(keep, ".tinylog")
		}
		if ignoreWeb {
			keep = append(keep, ".ignoreweb")
		}
		return strings.Join(keep, " ")
	}
	idx := -1
	var maxOrder int32
	nextID := bf.MaxBookmarkID + 1
	for i, rec := range bf.Bookmarks {
		if rec.ID >= nextID {
			nextID = rec.ID + 1
		}
		if rec.URL == rawURL && idx < 0 {
			idx = i
		}
		if rec.Parent == 0 && rec.Order > maxOrder {
			maxOrder = rec.Order
		}
	}
	now := time.Now().Unix()
	if idx >= 0 {
		rec := &bf.Bookmarks[idx]
		if t := strings.TrimSpace(title); t != "" {
			rec.Title = t
		}
		rec.Tags = tagsFor(rec.Tags)
	} else {
		if strings.TrimSpace(title) == "" {
			title = rawURL
		}
		bf.Bookmarks = append(bf.Bookmarks, BookmarkRecord{
			ID:      nextID,
			URL:     rawURL,
			Title:   strings.TrimSpace(title),
			Tags:    tagsFor(""),
			Created: now,
			Order:   maxOrder + 1,
			Source:  bookmarkSourceLocal,
		})
		if nextID > bf.MaxBookmarkID {
			bf.MaxBookmarkID = nextID
		}
	}
	bf.Modified = now
	if err := s.saveLocked(bf); err != nil {
		return nil, err
	}
	return wireBookmarks(bf.Bookmarks), nil
}

// RemoveSubscription removes the feed subscription tags from a bookmark,
// keeping the bookmark itself.
func (s *BookmarkStore) RemoveSubscription(rawURL string) ([]Bookmark, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	bf, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	changed := false
	for i := range bf.Bookmarks {
		rec := &bf.Bookmarks[i]
		if rec.URL != rawURL {
			continue
		}
		var keep []string
		for _, tag := range strings.Fields(rec.Tags) {
			isFeedTag := false
			for _, flag := range feedTagFlags {
				if tag == flag {
					isFeedTag = true
					break
				}
			}
			if !isFeedTag {
				keep = append(keep, tag)
			}
		}
		rec.Tags = strings.Join(keep, " ")
		changed = true
	}
	if changed {
		bf.Modified = time.Now().Unix()
		if err := s.saveLocked(bf); err != nil {
			return nil, err
		}
	}
	return wireBookmarks(bf.Bookmarks), nil
}

// AddFolder creates a new folder (empty URL record) at top level or inside an
// existing folder, with a fresh ID and order at the end of its siblings.
func (s *BookmarkStore) AddFolder(title string, parentID uint32) ([]Bookmark, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, fmt.Errorf("folder name cannot be empty")
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	bf, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	if parentID != 0 {
		found := false
		for _, rec := range bf.Bookmarks {
			if rec.ID == parentID {
				if rec.URL != "" {
					return nil, fmt.Errorf("destination is not a folder")
				}
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("destination folder not found")
		}
	}
	nextID := bf.MaxBookmarkID + 1
	var maxOrder int32
	for _, rec := range bf.Bookmarks {
		if rec.ID >= nextID {
			nextID = rec.ID + 1
		}
		if rec.Parent == parentID && rec.Order > maxOrder {
			maxOrder = rec.Order
		}
	}
	bf.Bookmarks = append(bf.Bookmarks, BookmarkRecord{
		ID:      nextID,
		Title:   title,
		Created: time.Now().Unix(),
		Parent:  parentID,
		Order:   maxOrder + 1,
		Source:  bookmarkSourceLocal,
	})
	if nextID > bf.MaxBookmarkID {
		bf.MaxBookmarkID = nextID
	}
	bf.Modified = time.Now().Unix()
	if err := s.saveLocked(bf); err != nil {
		return nil, err
	}
	return wireBookmarks(bf.Bookmarks), nil
}

// Update changes a record's title and/or parent folder (0 = top level). The
// target must be an existing folder and cannot be the record itself or one of
// its descendants (cycle safeguard). Moving appends the record to the end of
// its new folder via a fresh order value.
func (s *BookmarkStore) Update(id uint32, title string, parentID uint32) ([]Bookmark, error) {
	if id == 0 {
		return nil, fmt.Errorf("bookmark ID is required")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, fmt.Errorf("title cannot be empty")
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	bf, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	idx := -1
	byID := make(map[uint32]BookmarkRecord, len(bf.Bookmarks))
	for i, rec := range bf.Bookmarks {
		byID[rec.ID] = rec
		if rec.ID == id {
			idx = i
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("bookmark not found")
	}
	if parentID == id {
		return nil, fmt.Errorf("cannot move a bookmark into itself")
	}
	if parentID != 0 {
		target, ok := byID[parentID]
		if !ok {
			return nil, fmt.Errorf("destination folder not found")
		}
		if target.URL != "" {
			return nil, fmt.Errorf("destination is not a folder")
		}
		cur := target
		for steps := 0; steps < len(bf.Bookmarks)+1; steps++ {
			if cur.Parent == 0 {
				break
			}
			if cur.Parent == id {
				return nil, fmt.Errorf("cannot move a folder into its own subfolder")
			}
			next, ok := byID[cur.Parent]
			if !ok {
				break
			}
			cur = next
		}
	}
	rec := &bf.Bookmarks[idx]
	rec.Title = title
	bf.Modified = time.Now().Unix()
	if rec.Parent != parentID {
		var maxOrder int32
		for _, other := range bf.Bookmarks {
			if other.ID != id && other.Parent == parentID && other.Order > maxOrder {
				maxOrder = other.Order
			}
		}
		rec.Parent = parentID
		rec.Order = maxOrder + 1
	}
	if err := s.saveLocked(bf); err != nil {
		return nil, err
	}
	return wireBookmarks(bf.Bookmarks), nil
}

// RemoveByID deletes a record and, if it is a folder, all of its descendants.
func (s *BookmarkStore) RemoveByID(id uint32) ([]Bookmark, error) {
	if id == 0 {
		return nil, fmt.Errorf("bookmark ID is required")
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	bf, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	remove := map[uint32]bool{id: true}
	for changed := true; changed; {
		changed = false
		for _, rec := range bf.Bookmarks {
			if rec.Parent != 0 && remove[rec.Parent] && !remove[rec.ID] {
				remove[rec.ID] = true
				changed = true
			}
		}
	}
	kept := make([]BookmarkRecord, 0, len(bf.Bookmarks))
	for _, rec := range bf.Bookmarks {
		if remove[rec.ID] {
			continue
		}
		kept = append(kept, rec)
	}
	bf.Bookmarks = kept
	bf.Modified = time.Now().Unix()
	if err := s.saveLocked(bf); err != nil {
		return nil, err
	}
	return wireBookmarks(bf.Bookmarks), nil
}

// ApplySynced replaces the whole store with the merged result of a sync
// (every record becomes source "sync"); mergedModified is the sync archive's
// [modified] bookmarks timestamp that becomes the new baseline.
func (s *BookmarkStore) ApplySynced(records []BookmarkRecord, maxID uint32, recentFolder uint32, mergedModified int64) ([]Bookmark, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	bf, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	out := make([]BookmarkRecord, 0, len(records))
	for _, rec := range records {
		rec.Source = bookmarkSourceSync
		out = append(out, rec)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Parent != out[j].Parent {
			return out[i].Parent < out[j].Parent
		}
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].ID < out[j].ID
	})
	bf.Bookmarks = out
	if maxID > bf.MaxBookmarkID {
		bf.MaxBookmarkID = maxID
	}
	for _, rec := range out {
		if rec.ID > bf.MaxBookmarkID {
			bf.MaxBookmarkID = rec.ID
		}
	}
	if recentFolder > 0 {
		bf.RecentFolder = recentFolder
	}
	bf.Modified = mergedModified
	if err := s.saveLocked(bf); err != nil {
		return nil, err
	}
	return wireBookmarks(bf.Bookmarks), nil
}

// ReplaceSynced replaces all records originating from the sync server with
// remote, preserving local bookmarks. If a local bookmark has the same URL as
// a remote one the remote record wins (no duplicate is created). maxID and
// recentFolder come from the sync archive metadata; maxID only ever grows so
// a new local bookmark can never reuse a synced ID.
func (s *BookmarkStore) ReplaceSynced(remote []BookmarkRecord, maxID uint32, recentFolder uint32) ([]Bookmark, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	bf, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	remoteURLs := make(map[string]bool, len(remote))
	for _, rec := range remote {
		if rec.URL != "" {
			remoteURLs[rec.URL] = true
		}
	}
	local := make([]BookmarkRecord, 0)
	for _, rec := range bf.Bookmarks {
		if rec.Source == bookmarkSourceSync {
			continue
		}
		if rec.URL != "" && remoteURLs[rec.URL] {
			continue // adopted from the server instead of duplicated
		}
		local = append(local, rec)
	}
	merged := make([]BookmarkRecord, 0, len(remote)+len(local))
	usedIDs := make(map[uint32]bool, len(remote)+len(local))
	nextID := bf.MaxBookmarkID
	if maxID > nextID {
		nextID = maxID
	}
	for _, rec := range remote {
		rec.Source = bookmarkSourceSync
		merged = append(merged, rec)
		if rec.ID > 0 {
			usedIDs[rec.ID] = true
		}
		if rec.ID > nextID {
			nextID = rec.ID
		}
	}
	// Local bookmarks keep their IDs unless a remote record now uses the same
	// ID (the two stores were numbered independently); collisions are given a
	// fresh ID above everything seen so far. IDs stay unique across the file.
	for i := range local {
		if local[i].Source == "" {
			local[i].Source = bookmarkSourceLocal
		}
		if local[i].ID == 0 || usedIDs[local[i].ID] {
			nextID++
			local[i].ID = nextID
		}
		if local[i].ID > nextID {
			nextID = local[i].ID
		}
		usedIDs[local[i].ID] = true
		merged = append(merged, local[i])
	}
	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].Parent != merged[j].Parent {
			return merged[i].Parent < merged[j].Parent
		}
		return merged[i].Order < merged[j].Order
	})
	bf.Bookmarks = merged
	if nextID > bf.MaxBookmarkID {
		bf.MaxBookmarkID = nextID
	}
	if recentFolder > 0 {
		bf.RecentFolder = recentFolder
	}
	if err := s.saveLocked(bf); err != nil {
		return nil, err
	}
	return wireBookmarks(bf.Bookmarks), nil
}
