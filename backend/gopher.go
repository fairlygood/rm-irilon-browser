package main

import (
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"time"
)

// Gopher support (RFC 1436 + RFC 4266 URL scheme).
//
// A gopher URL is gopher://host[:port]/<itemtype><selector> (port 70 by
// default). Search items (type 7) carry their terms tab-separated after the
// selector, percent-encoded as %09 in the URL. gophers:// is the same protocol
// over TLS.

// gopherTarget is a parsed gopher(s) URL.
type gopherTarget struct {
	scheme   string
	host     string
	port     string
	itemType byte
	selector string
	query    string
}

// isGopherItemType reports whether c is a valid RFC 1436 item type (plus the
// commonly used 'd' document and 'h' html types).
func isGopherItemType(c byte) bool {
	switch c {
	case '0', '1', '2', '3', '4', '5', '6', '7', '8', '9', '+', 'T', 'g', 'I', 'i', 'h', 's', ';', 'd':
		return true
	}
	return false
}

// parseGopherURL parses a gopher:// or gophers:// URL into its parts.
func parseGopherURL(raw string) (*gopherTarget, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid gopher URL: %v", err)
	}
	if u.Scheme != "gopher" && u.Scheme != "gophers" {
		return nil, fmt.Errorf("not a gopher URL: %s", raw)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("invalid gopher URL (no host): %s", raw)
	}
	port := u.Port()
	if port == "" {
		port = "70"
	}

	// u.Path is already percent-decoded (so %09 appears as a tab).
	path := strings.TrimPrefix(u.Path, "/")
	itemType := byte('1')
	selector := ""
	if path != "" {
		if isGopherItemType(path[0]) {
			itemType = path[0]
			selector = path[1:]
		} else {
			selector = path
		}
	}

	// Search terms: %09 in the path (decoded to a tab) splits selector and
	// query. Some clients put them in the URL query string (?) instead.
	query := ""
	if strings.ContainsRune(u.RawQuery, '%') {
		if decoded, err := url.QueryUnescape(u.RawQuery); err == nil {
			query = decoded
		} else {
			query = u.RawQuery
		}
	} else {
		query = u.RawQuery
	}
	if idx := strings.IndexByte(selector, '\t'); idx >= 0 {
		if query == "" {
			query = selector[idx+1:]
		}
		selector = selector[:idx]
	}

	return &gopherTarget{
		scheme:   u.Scheme,
		host:     host,
		port:     port,
		itemType: itemType,
		selector: selector,
		query:    query,
	}, nil
}

func isGopherSelectorSafe(c byte) bool {
	if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
		return true
	}
	switch c {
	case '-', '.', '_', '~', '/', '!', '$', '&', '\'', '(', ')', '*', '+', ',', ';', '=', ':', '@':
		return true
	}
	return false
}

func isGopherQuerySafe(c byte) bool {
	if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
		return true
	}
	switch c {
	case '-', '.', '_', '~':
		return true
	}
	return false
}

func escapeGopher(s string, safe func(byte) bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if safe(c) {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// buildGopherURL builds a gopher URL from its parts. The port is omitted when
// it is the default 70.
func buildGopherURL(scheme, host, port string, itemType byte, selector, query string) string {
	var b strings.Builder
	b.WriteString(scheme)
	b.WriteString("://")
	if port == "" || port == "70" {
		if strings.Contains(host, ":") {
			b.WriteString("[" + host + "]")
		} else {
			b.WriteString(host)
		}
	} else {
		b.WriteString(net.JoinHostPort(host, port))
	}
	b.WriteString("/")
	if itemType != 0 {
		b.WriteByte(itemType)
	}
	b.WriteString(escapeGopher(selector, isGopherSelectorSafe))
	if query != "" {
		b.WriteString("%09")
		b.WriteString(escapeGopher(query, isGopherQuerySafe))
	}
	return b.String()
}

// buildGopherSearchURL returns rawURL with the user's search input appended
// as the type-7 query.
func buildGopherSearchURL(rawURL, input string) (string, error) {
	target, err := parseGopherURL(rawURL)
	if err != nil {
		return "", err
	}
	return buildGopherURL(target.scheme, target.host, target.port, target.itemType, target.selector, input), nil
}

// gopherMenuToGemtext converts a type-1 menu body into gemtext the existing
// renderer understands: selectable items become links, info lines become text.
func gopherMenuToGemtext(body []byte, source *gopherTarget) string {
	text := strings.ReplaceAll(string(body), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	var out []string
	for _, line := range lines {
		if line == "." {
			continue
		}
		if line == "" {
			// Preserve spacing between menu blocks.
			out = append(out, "")
			continue
		}
		itemType := line[0]
		if !isGopherItemType(itemType) {
			// Not a menu line (some servers return plain text); show as-is.
			out = append(out, line)
			continue
		}
		fields := strings.Split(line, "\t")
		display := strings.TrimSpace(fields[0][1:])

		switch itemType {
		case 'i':
			// Info lines are the menu's text and vertical spacing: a blank
			// info line becomes a paragraph break.
			out = append(out, display)
			continue
		case '3':
			msg := "Error"
			if display != "" {
				msg = "Error: " + display
			}
			out = append(out, msg)
			continue
		}

		if len(fields) < 4 || fields[1] == "" && fields[2] == "" {
			// Malformed or selector-less line: render the display text only.
			if display != "" {
				out = append(out, display)
			}
			continue
		}
		selector, host, port := fields[1], fields[2], fields[3]
		scheme := "gopher"
		if source != nil && source.scheme == "gophers" &&
			strings.EqualFold(host, source.host) && port == source.port {
			scheme = "gophers"
		}
		if host == "" || port == "" {
			continue
		}
		linkURL := buildGopherURL(scheme, host, port, itemType, selector, "")
		label := display
		if label == "" {
			label = selector
		}
		if label == "" {
			label = host
		}
		out = append(out, "=> "+linkURL+" "+label)
	}
	return strings.Join(out, "\n")
}

// unsupportedGopherMessage returns a user-facing line for item types this app
// cannot display.
func unsupportedGopherMessage(itemType byte) string {
	switch itemType {
	case 'h':
		return "HTML content is not supported on this device."
	case 's', ';':
		return "Audio/video content is not supported on this device."
	case 'd':
		return "Document content is not supported on this device."
	case '2':
		return "CSO phonebook servers are not supported."
	case '8', 'T':
		return "Telnet links cannot be opened on this device."
	case '3':
		return "The server returned an error."
	default:
		return "[Binary content - not displaying]"
	}
}

// detectImageMime sniffs common image formats for gopher image items (g, I),
// falling back to the item type's historical format.
func detectImageMime(data []byte, itemType byte) string {
	switch {
	case len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n":
		return "image/png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8:
		return "image/jpeg"
	case len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
		return "image/gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		return "image/webp"
	case len(data) >= 5 && strings.HasPrefix(strings.ToLower(strings.TrimSpace(string(data[:min(len(data), 256)]))), "<svg"):
		return "image/svg+xml"
	}
	if itemType == 'g' {
		return "image/gif"
	}
	return "image/*"
}

// fetchGopherPage retrieves a gopher URL and answers the frontend in the same
// GEMINI_RESPONSE / INPUT_REQUEST / INLINE_IMAGE_RESPONSE shapes as Gemini.
func (b *GeminiBackend) fetchGopherPage(replier *BackendReplier, rawURL string, gen uint64) {
	if b.stale(gen) {
		return
	}
	target, err := parseGopherURL(rawURL)
	if err != nil {
		b.sendError(replier, rawURL, err.Error(), gen)
		return
	}

	// A search item with no terms yet: prompt the user, then re-issue the
	// request via handleInputResponse (type 402).
	if target.itemType == '7' && target.query == "" {
		b.sendInputRequest(replier, rawURL, fmt.Sprintf("Search %s:", target.host), false, gen)
		return
	}

	addr := net.JoinHostPort(target.host, target.port)
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	if target.scheme == "gophers" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{
			InsecureSkipVerify: true,
			ServerName:         target.host,
		})
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		b.sendError(replier, rawURL, fmt.Sprintf("Connection failed: %v", err), gen)
		return
	}
	defer conn.Close()

	if err := conn.SetDeadline(time.Now().Add(requestTimeout)); err != nil {
		b.sendError(replier, rawURL, fmt.Sprintf("Failed to set deadline: %v", err), gen)
		return
	}

	request := target.selector
	if target.query != "" {
		request += "\t" + target.query
	}
	request += "\r\n"
	if _, err := conn.Write([]byte(request)); err != nil {
		b.sendError(replier, rawURL, fmt.Sprintf("Failed to send request: %v", err), gen)
		return
	}

	response, err := io.ReadAll(io.LimitReader(conn, maxResponseSize+1))
	if err != nil {
		b.sendError(replier, rawURL, fmt.Sprintf("Failed to read response: %v", err), gen)
		return
	}
	if len(response) > maxResponseSize {
		b.sendError(replier, rawURL, fmt.Sprintf("Response too large (limit %d MB)", maxResponseSize/(1024*1024)), gen)
		return
	}

	switch target.itemType {
	case '0':
		// Plain text file: show verbatim (CRLF normalised).
		text := strings.ReplaceAll(string(response), "\r\n", "\n")
		b.sendPage(replier, rawURL, text, true, gen)
	case '1', '7':
		gemtext := gopherMenuToGemtext(response, target)
		b.sendPage(replier, rawURL, gemtext, false, gen)
	case 'g', 'I':
		mime := detectImageMime(response, target.itemType)
		b.handleImageContent(replier, rawURL, mime, response, gen)
	default:
		b.sendPage(replier, rawURL, unsupportedGopherMessage(target.itemType), true, gen)
	}
}
