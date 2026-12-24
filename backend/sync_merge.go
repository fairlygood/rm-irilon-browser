package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"sort"
	"strconv"
	"strings"
)

// ---- bookmark field maps and three-way merge ---------------------------------

var bookmarkSyncFields = []string{
	"url", "title", "tags", "icon", "created", "originalurl", "notes", "identity", "parent", "order",
}

// bookmarkToFields normalises a record to Lagrange's field strings so base,
// local and remote records compare field by field.
func bookmarkToFields(r BookmarkRecord) map[string]string {
	return map[string]string{
		"url":         r.URL,
		"title":       r.Title,
		"tags":        r.Tags,
		"icon":        strconv.FormatInt(r.Icon, 10),
		"created":     strconv.FormatInt(r.Created, 10),
		"originalurl": r.OriginalURL,
		"notes":       r.Notes,
		"identity":    r.Identity,
		"parent":      strconv.FormatUint(uint64(r.Parent), 10),
		"order":       strconv.FormatInt(int64(r.Order), 10),
	}
}

func fieldsToBookmark(id uint32, f map[string]string) BookmarkRecord {
	rec := BookmarkRecord{
		ID:          id,
		URL:         f["url"],
		Title:       f["title"],
		Tags:        f["tags"],
		OriginalURL: f["originalurl"],
		Notes:       f["notes"],
		Identity:    f["identity"],
	}
	rec.Icon, _ = strconv.ParseInt(f["icon"], 10, 64)
	rec.Created, _ = strconv.ParseInt(f["created"], 10, 64)
	if p, err := strconv.ParseUint(f["parent"], 10, 32); err == nil {
		rec.Parent = uint32(p)
	}
	if o, err := strconv.ParseInt(f["order"], 10, 32); err == nil {
		rec.Order = int32(o)
	}
	return rec
}

func recordsEqual(a, b []BookmarkRecord) bool {
	if len(a) != len(b) {
		return false
	}
	am := make(map[uint32]BookmarkRecord, len(a))
	for _, r := range a {
		am[r.ID] = r
	}
	for _, r := range b {
		ar, ok := am[r.ID]
		if !ok {
			return false
		}
		af := bookmarkToFields(ar)
		bf := bookmarkToFields(r)
		for _, name := range bookmarkSyncFields {
			if af[name] != bf[name] {
				return false
			}
		}
	}
	return true
}

// mergeField implements Lagrange's mergeField_SyncMerge_: if local is
// unchanged take remote; else if remote is unchanged or both agree take
// local; else both changed differently → the more recently modified side.
func mergeField(base *map[string]string, local, remote map[string]string, name string, preferLocal bool) string {
	lv := local[name]
	rv := remote[name]
	baseVal, hasBase := "", false
	if base != nil {
		baseVal, hasBase = (*base)[name]
	}
	localChanged := !hasBase || lv != baseVal
	remoteChanged := !hasBase || rv != baseVal
	if !localChanged {
		return rv
	}
	if !remoteChanged || lv == rv {
		return lv
	}
	if preferLocal {
		return lv
	}
	return rv
}

func sameNewBookmark(local, remote BookmarkRecord) bool {
	lFolder := local.URL == ""
	rFolder := remote.URL == ""
	if lFolder != rFolder {
		return false
	}
	if lFolder {
		return local.Title == remote.Title && local.Created == remote.Created
	}
	return local.URL == remote.URL && local.Identity == remote.Identity &&
		(local.Created == remote.Created || local.Created == 0 || remote.Created == 0)
}

// mergeBookmarks performs a three-way merge of Lagrange bookmarks records:
//
//	base   = bookmarks from the last synced archive (pristine)
//	local  = current tablet store (including local-only bookmarks)
//	remote = bookmarks from the archive just downloaded
//
// Rules match Lagrange: records present on one side only (not in base) are
// creations; records missing on either side when in base are deletions and
// stay deleted; field conflicts go to the more recently modified side; new
// local IDs colliding with distinct new remote IDs are renumbered; orphaned
// children of deleted folders move to the top level.
func mergeBookmarks(base, local, remote []BookmarkRecord, maxID uint32,
	localModified, remoteModified int64) (merged []BookmarkRecord, newMaxID uint32, mergedModified int64, changed bool, err error) {
	newMaxID = maxID
	for _, list := range [][]BookmarkRecord{base, local, remote} {
		for _, r := range list {
			if r.ID > newMaxID {
				newMaxID = r.ID
			}
		}
	}
	if len(local) == 0 && len(base) > 0 && localModified == 0 {
		return nil, newMaxID, 0, false, fmt.Errorf("local bookmark store is empty; refusing to propagate deletions to the sync server")
	}
	baseByID := make(map[uint32]BookmarkRecord, len(base))
	remoteByID := make(map[uint32]BookmarkRecord, len(remote))
	for _, r := range base {
		baseByID[r.ID] = r
	}
	for _, r := range remote {
		remoteByID[r.ID] = r
	}
	// Fresh-state / accidental-loss safeguard: if the local store has never
	// been edited since it was last synced (Modified == 0) and shares no
	// matching records with base, treat it as a fresh install and adopt the
	// remote bookmarks instead of uploading local defaults or deletions. If it
	// only matches part of base, refuse to propagate the missing records as
	// deletions.
	if len(baseByID) > 0 && len(remoteByID) > 0 && localModified == 0 {
		overlap := 0
		// Count local records that logically match a base record.
		for _, l := range local {
			b, ok := baseByID[l.ID]
			if !ok {
				continue
			}
			if b.URL != "" || l.URL != "" {
				if b.URL == l.URL {
					overlap++
				}
			} else if b.Title == l.Title {
				overlap++
			}
		}
		if overlap == 0 {
			adopted := make([]BookmarkRecord, len(remote))
			copy(adopted, remote)
			max := maxID
			for _, r := range adopted {
				if r.ID > max {
					max = r.ID
				}
			}
			return adopted, max, remoteModified, false, nil
		}
		if overlap < len(baseByID) {
			return nil, newMaxID, 0, false, fmt.Errorf("local bookmark store lost synced records without a recorded local change; refusing to upload deletions")
		}
	}

	// Copy local records and resolve ID collisions where both sides created
	// different bookmarks with the same numeric ID since the last sync.
	normLocal := make([]BookmarkRecord, len(local))
	copy(normLocal, local)
	remap := map[uint32]uint32{}
	usedRemote := map[uint32]bool{}
	for id := range remoteByID {
		usedRemote[id] = true
	}
	for i := range normLocal {
		rec := &normLocal[i]
		if _, inBase := baseByID[rec.ID]; inBase {
			continue
		}
		r, inRemote := remoteByID[rec.ID]
		if !inRemote {
			continue
		}
		if sameNewBookmark(*rec, r) {
			continue // same bookmark created/edited on both sides; merge fields
		}
		newMaxID++
		remap[rec.ID] = newMaxID
		rec.ID = newMaxID
	}
	// Propagate folder ID remaps to their children.
	if len(remap) > 0 {
		for i := range normLocal {
			if newParent, ok := remap[normLocal[i].Parent]; ok {
				normLocal[i].Parent = newParent
			}
		}
	}
	// Also renumber new local records whose ID was never in base/remote but
	// falls below the shared high-water mark and could collide later? Their
	// ID is unique across the union now, which is what matters.
	localByID := make(map[uint32]BookmarkRecord, len(normLocal))
	for _, r := range normLocal {
		localByID[r.ID] = r
	}

	preferLocal := localModified > remoteModified
	union := map[uint32]bool{}
	for _, m := range []map[uint32]BookmarkRecord{baseByID, localByID, remoteByID} {
		for id := range m {
			union[id] = true
		}
	}
	out := make([]BookmarkRecord, 0, len(union))
	for id := range union {
		b, hasB := baseByID[id]
		l, hasL := localByID[id]
		r, hasR := remoteByID[id]
		var rec BookmarkRecord
		switch {
		case hasL && hasR:
			var bf *map[string]string
			if hasB {
				bm := bookmarkToFields(b)
				bf = &bm
			}
			lf := bookmarkToFields(l)
			rf := bookmarkToFields(r)
			mergedFields := make(map[string]string, len(bookmarkSyncFields))
			for _, name := range bookmarkSyncFields {
				mergedFields[name] = mergeField(bf, lf, rf, name, preferLocal)
			}
			rec = fieldsToBookmark(id, mergedFields)
		case hasL || hasR:
			if hasB {
				continue // deleted on one side: deletion wins
			}
			if hasL {
				rec = l
			} else {
				rec = r
			}
		default:
			continue
		}
		rec.ID = id
		out = append(out, rec)
	}
	// Children of deleted folders move to the top level (Lagrange behaviour).
	exists := make(map[uint32]bool, len(out))
	for _, r := range out {
		exists[r.ID] = true
	}
	for i := range out {
		if out[i].Parent != 0 && !exists[out[i].Parent] {
			out[i].Parent = 0
		}
		if out[i].ID > newMaxID {
			newMaxID = out[i].ID
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	mergedModified = localModified
	if remoteModified > mergedModified {
		mergedModified = remoteModified
	}
	return out, newMaxID, mergedModified, !recordsEqual(out, remote), nil
}

// ---- Lagrange archive serialisation ------------------------------------------

// tomlQuote matches Lagrange's quote_String escapes (TOML basic string).
func tomlQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// serializeBookmarksINI writes the TOML subset Lagrange's bookmarks.ini uses.
func serializeBookmarksINI(records []BookmarkRecord, recentFolder uint32) []byte {
	var b strings.Builder
	if recentFolder != 0 {
		fmt.Fprintf(&b, "recentfolder = %d\n\n", recentFolder)
	}
	sorted := make([]BookmarkRecord, len(records))
	copy(sorted, records)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	for _, r := range sorted {
		fmt.Fprintf(&b, "[%d]\n", r.ID)
		if r.URL != "" {
			fmt.Fprintf(&b, "url = %s\n", tomlQuote(r.URL))
		}
		if r.Title != "" {
			fmt.Fprintf(&b, "title = %s\n", tomlQuote(r.Title))
		}
		if r.Tags != "" {
			fmt.Fprintf(&b, "tags = %s\n", tomlQuote(r.Tags))
		}
		if r.Icon != 0 {
			fmt.Fprintf(&b, "icon = 0x%x\n", r.Icon)
		}
		if r.Created != 0 {
			fmt.Fprintf(&b, "created = %d\n", r.Created)
		}
		if r.OriginalURL != "" {
			fmt.Fprintf(&b, "originalurl = %s\n", tomlQuote(r.OriginalURL))
		}
		if r.Notes != "" {
			fmt.Fprintf(&b, "notes = %s\n", tomlQuote(r.Notes))
		}
		if r.Identity != "" {
			fmt.Fprintf(&b, "identity = %s\n", tomlQuote(r.Identity))
		}
		if r.Parent != 0 {
			fmt.Fprintf(&b, "parent = %d\n", r.Parent)
		}
		if r.Order != 0 {
			fmt.Fprintf(&b, "order = %d\n", r.Order)
		}
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

func syncModifiedTimes(entries map[string][]byte) map[string]string {
	out := map[string]string{}
	if data, ok := entries["sync.ini"]; ok {
		_, sections, err := parseLagrangeINI(data)
		if err == nil {
			for _, sec := range sections {
				if strings.EqualFold(sec.Name, "modified") {
					for k, v := range sec.Fields {
						out[k] = v
					}
				}
			}
		}
	}
	return out
}

func syncModifiedBookmarks(entries map[string][]byte) int64 {
	if v, ok := syncModifiedTimes(entries)["bookmarks"]; ok {
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	}
	return 0
}

// serializeSyncINI updates the metadata for a new uploaded generation while
// keeping the other per-type modified timestamps.
func serializeSyncINI(entries map[string][]byte, generation uint64, maxBookmarkID uint32, mergedModified int64, visitedModified ...int64) []byte {
	modified := syncModifiedTimes(entries)
	modified["bookmarks"] = strconv.FormatInt(mergedModified, 10)
	if len(visitedModified) > 0 && visitedModified[0] > 0 {
		modified["visited"] = strconv.FormatInt(visitedModified[0], 10)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "format = %d\ngeneration = %d\nmaxbookmarkid = %d\n\n[modified]\n",
		syncSupportedFormat, generation, maxBookmarkID)
	keys := make([]string, 0, len(modified))
	for k := range modified {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "%s = %s\n", k, modified[k])
	}
	return []byte(b.String())
}

func buildSyncArchiveZip(entries map[string][]byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !safeArchiveEntryName(name) {
			return nil, fmt.Errorf("unsafe archive entry %q", name)
		}
		w, err := zw.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(entries[name]); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// encryptSyncArchive is the inverse of decryptSyncData, used for uploads.
func encryptSyncArchive(plain, seed []byte) ([]byte, error) {
	block, err := aes.NewCipher(deriveSyncKey(seed))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	magic := []byte(syncDataMagic)
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := append([]byte{}, magic...)
	out = append(out, nonce...)
	out = append(out, gcm.Seal(nil, nonce, plain, magic)...)
	return out, nil
}

// uploadSyncData PUTs a full archive with Titan, conditional on baseGen.
// Returns stale=true on status 40 (another client uploaded meanwhile).
func uploadSyncData(serverURL string, id *syncIdentity, kh *KnownHosts, baseGen uint64, wire []byte) (newGen uint64, stale bool, err error) {
	conn, host, port, basePath, err := dialSyncServer(serverURL, id, kh)
	if err != nil {
		return 0, false, err
	}
	defer conn.Close()
	authority := net.JoinHostPort(host, port)
	if port == "1965" {
		authority = host
		if strings.Contains(host, ":") {
			authority = "[" + host + "]"
		}
	}
	req := fmt.Sprintf("titan://%s%s/data;size=%d?%d\r\n", authority, basePath, len(wire), baseGen)
	if _, err := conn.Write([]byte(req)); err != nil {
		return 0, false, fmt.Errorf("failed to send sync upload: %v", err)
	}
	if _, err := conn.Write(wire); err != nil {
		return 0, false, fmt.Errorf("failed to send sync upload data: %v", err)
	}
	r := bufio.NewReaderSize(conn, 4096)
	header, err := readLineLimited(r, maxSyncHeaderSize)
	if err != nil {
		return 0, false, fmt.Errorf("failed to read upload response: %v", err)
	}
	header = strings.TrimRight(header, "\r")
	if len(header) < 2 {
		return 0, false, fmt.Errorf("malformed upload response")
	}
	status, err := strconv.Atoi(header[:2])
	if err != nil {
		return 0, false, fmt.Errorf("malformed upload status")
	}
	meta := ""
	if len(header) > 3 {
		meta = strings.TrimSpace(header[3:])
	}
	if status == 40 && meta == "stale" {
		return 0, true, nil
	}
	if status != 20 {
		return 0, false, fmt.Errorf("sync upload failed: %d %s", status, meta)
	}
	body, err := io.ReadAll(io.LimitReader(r, 1024))
	if err != nil {
		return 0, false, fmt.Errorf("failed to read upload result: %v", err)
	}
	nl := bytes.IndexByte(body, '\n')
	if nl <= 0 {
		return 0, false, fmt.Errorf("sync upload returned no generation")
	}
	gen, err := strconv.ParseUint(string(bytes.TrimSpace(body[:nl])), 10, 64)
	if err != nil {
		return 0, false, fmt.Errorf("sync upload returned an invalid generation")
	}
	return gen, false, nil
}
