package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Lagrange visited.txt lines: "<unix-seconds> <4-digit hex flags> <url>\n",
// sorted by URL. Flags: 0x1 transient, 0x2 kept, 0x4 marked as read.
const visitedReadFlags = 0x1 | 0x2 | 0x4

type visitedMark struct {
	When  int64
	Flags uint16
}

// visitedMark is one local read pending upload into visited.txt.
type pendingRead struct {
	URL    string
	Posted int64 // entry posted time, for fragment (headings/tinylog) entries
}

func parseVisitedTxt(data []byte) map[string]visitedMark {
	out := map[string]visitedMark{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		line = strings.TrimLeft(line, " \t")
		if line == "" {
			continue
		}
		sp := strings.IndexAny(line, " \t")
		if sp <= 0 {
			continue
		}
		when, err := strconv.ParseInt(line[:sp], 10, 64)
		if err != nil || when <= 0 {
			continue
		}
		rest := strings.TrimLeft(line[sp:], " \t")
		sp2 := strings.IndexAny(rest, " \t")
		if sp2 <= 0 {
			continue
		}
		flags, err := strconv.ParseUint(rest[:sp2], 16, 16)
		if err != nil {
			continue
		}
		u := strings.TrimLeft(rest[sp2:], " \t")
		if u == "" {
			continue
		}
		prev, exists := out[u]
		if !exists || when >= prev.When {
			out[u] = visitedMark{When: when, Flags: uint16(flags)}
		}
	}
	return out
}

func serializeVisitedTxt(marks map[string]visitedMark) []byte {
	urls := make([]string, 0, len(marks))
	for u := range marks {
		urls = append(urls, u)
	}
	sort.Strings(urls)
	var b strings.Builder
	for _, u := range urls {
		m := marks[u]
		fmt.Fprintf(&b, "%d %04x %s\n", m.When, m.Flags, u)
	}
	return []byte(b.String())
}

// applyPendingReads folds local read marks into the visited map the way
// Lagrange records feed entries as read:
//   - ordinary entry URL: visited now with kept/transient/marked-as-read flags;
//   - headings/tinylog entry URL ("page#fragment"): the page URL's visit time
//     moves to the entry's posted time (that is what Lagrange's unread check
//     compares against), with the same flags.
func applyPendingReads(visited map[string]visitedMark, pending []pendingRead, now int64) bool {
	changed := false
	for _, p := range pending {
		u := strings.TrimSpace(p.URL)
		if u == "" {
			continue
		}
		if idx := strings.IndexByte(u, '#'); idx >= 0 {
			base := u[:idx]
			when := p.Posted
			if when <= 0 {
				when = now
			}
			e := visited[base]
			if when > e.When {
				e.When = when
				changed = true
			}
			if e.Flags&visitedReadFlags != visitedReadFlags {
				e.Flags |= visitedReadFlags
				changed = true
			}
			if e.When == 0 {
				e.When = when
				changed = true
			}
			visited[base] = e
			continue
		}
		e := visited[u]
		if e.When != now {
			e.When = now
			changed = true
		}
		if e.Flags&visitedReadFlags != visitedReadFlags {
			e.Flags |= visitedReadFlags
			changed = true
		}
		visited[u] = e
	}
	return changed
}
