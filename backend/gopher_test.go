package main

import (
	"encoding/binary"
	"encoding/json"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestParseGopherURL(t *testing.T) {
	cases := []struct {
		raw      string
		scheme   string
		host     string
		port     string
		itemType byte
		selector string
		query    string
	}{
		{"gopher://example.com", "gopher", "example.com", "70", '1', "", ""},
		{"gopher://example.com/", "gopher", "example.com", "70", '1', "", ""},
		{"gopher://example.com/1/", "gopher", "example.com", "70", '1', "/", ""},
		{"gopher://example.com/1/About", "gopher", "example.com", "70", '1', "/About", ""},
		{"gopher://example.com:7070/0/readme.txt", "gopher", "example.com", "7070", '0', "/readme.txt", ""},
		{"gopher://example.com/7/query%09cats%20and%20dogs", "gopher", "example.com", "70", '7', "/query", "cats and dogs"},
		{"gophers://example.com/1/secure", "gophers", "example.com", "70", '1', "/secure", ""},
		{"gopher://[::1]:7070/1/", "gopher", "::1", "7070", '1', "/", ""},
		{"gopher://example.com/about", "gopher", "example.com", "70", '1', "about", ""},
	}
	for _, c := range cases {
		got, err := parseGopherURL(c.raw)
		if err != nil {
			t.Errorf("parseGopherURL(%q): %v", c.raw, err)
			continue
		}
		if got.scheme != c.scheme || got.host != c.host || got.port != c.port ||
			got.itemType != c.itemType || got.selector != c.selector || got.query != c.query {
			t.Errorf("parseGopherURL(%q) = %+v, want %+v", c.raw, got, c)
		}
	}
}

func TestBuildGopherURLRoundTrip(t *testing.T) {
	url := buildGopherURL("gopher", "example.com", "70", '1', "/a b?c%d", "")
	if !strings.HasPrefix(url, "gopher://example.com/1/") {
		t.Errorf("unexpected URL: %q", url)
	}
	target, err := parseGopherURL(url)
	if err != nil {
		t.Fatalf("parse back: %v", err)
	}
	if target.selector != "/a b?c%d" {
		t.Errorf("selector round-trip = %q", target.selector)
	}

	url = buildGopherURL("gopher", "example.com", "7070", '0', "/file.txt", "")
	if url != "gopher://example.com:7070/0/file.txt" {
		t.Errorf("non-default port URL = %q", url)
	}
}

func TestBuildGopherSearchURL(t *testing.T) {
	target, err := parseGopherURL("gopher://example.com/7/query")
	if err != nil {
		t.Fatal(err)
	}
	if target.itemType != '7' || target.query != "" {
		t.Fatalf("unexpected target: %+v", target)
	}
	u, err := buildGopherSearchURL("gopher://example.com/7/query", "cats & dogs")
	if err != nil {
		t.Fatal(err)
	}
	back, err := parseGopherURL(u)
	if err != nil {
		t.Fatalf("parse search url %q: %v", u, err)
	}
	if back.query != "cats & dogs" || back.selector != "/query" || back.itemType != '7' {
		t.Errorf("search url round-trip = %+v (url %s)", back, u)
	}
}

func TestGopherMenuToGemtext(t *testing.T) {
	menu := strings.Join([]string{
		"iWelcome to the gopherhole\tfake\t(NULL)\t0",
		"1About this server\t/about\texample.com\t70",
		"0Read me\t/readme.txt\texample.com\t7070",
		"gPicture\t/pic.gif\texample.com\t70",
		"7Search all gopherholes\t/v2/v2index\tgopher.example.com\t70",
		"i",
		"3File not found\t\texample.com\t70",
		".",
	}, "\r\n")
	source := &gopherTarget{scheme: "gopher", host: "source.example", port: "70"}
	got := gopherMenuToGemtext([]byte(menu), source)
	for _, want := range []string{
		"Welcome to the gopherhole",
		"=> gopher://example.com/1/about About this server",
		"=> gopher://example.com:7070/0/readme.txt Read me",
		"=> gopher://example.com/g/pic.gif Picture",
		"=> gopher://gopher.example.com/7/v2/v2index Search all gopherholes",
		"Error: File not found",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("menu output missing %q\n--- got ---\n%s", want, got)
		}
	}
	if strings.Contains(got, "fake") {
		t.Errorf("info line leaked host fields: %s", got)
	}
}

func TestGopherMenuKeepsGophersSchemeForSameHost(t *testing.T) {
	menu := "1Same host\t/x\texample.com\t70\r\n1Other host\t/y\tother.example\t70\r\n"
	source := &gopherTarget{scheme: "gophers", host: "example.com", port: "70"}
	got := gopherMenuToGemtext([]byte(menu), source)
	if !strings.Contains(got, "gophers://example.com/1/x") {
		t.Errorf("same-host link lost gophers scheme:\n%s", got)
	}
	if !strings.Contains(got, "gopher://other.example/1/y") {
		t.Errorf("cross-host link should use gopher:\n%s", got)
	}
}

func TestDetectImageMime(t *testing.T) {
	if got := detectImageMime([]byte("\x89PNG\r\n\x1a\nrest"), 'I'); got != "image/png" {
		t.Errorf("png = %q", got)
	}
	if got := detectImageMime([]byte{0xff, 0xd8, 0xff, 0}, 'I'); got != "image/jpeg" {
		t.Errorf("jpeg = %q", got)
	}
	if got := detectImageMime([]byte("GIF89a..."), 'I'); got != "image/gif" {
		t.Errorf("gif = %q", got)
	}
	if got := detectImageMime([]byte("unknown"), 'g'); got != "image/gif" {
		t.Errorf("type g fallback = %q", got)
	}
	if got := detectImageMime([]byte("unknown"), 'I'); got != "image/*" {
		t.Errorf("type I fallback = %q", got)
	}
}

// socketPairReplier returns a BackendReplier whose writes can be read from the
// returned fd, plus a reader that decodes one message.
func socketPairReplier(t *testing.T) (*BackendReplier, func() (uint32, string)) {
	t.Helper()
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET, 0)
	if err != nil {
		t.Fatalf("socketpair: %v", err)
	}
	t.Cleanup(func() {
		syscall.Close(fds[0])
		syscall.Close(fds[1])
	})
	readMessage := func() (uint32, string) {
		_ = syscall.SetsockoptTimeval(fds[1], syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &syscall.Timeval{Sec: 2})
		hdr := make([]byte, 8)
		n, err := syscall.Read(fds[1], hdr)
		if err != nil || n < 8 {
			t.Fatalf("read header: n=%d err=%v", n, err)
		}
		msgType := binary.LittleEndian.Uint32(hdr[0:4])
		length := binary.LittleEndian.Uint32(hdr[4:8])
		if length == 0 {
			return msgType, ""
		}
		buf := make([]byte, length)
		n, err = syscall.Read(fds[1], buf)
		if err != nil || uint32(n) < length {
			t.Fatalf("read content: n=%d err=%v", n, err)
		}
		return msgType, string(buf[:n])
	}
	return &BackendReplier{fd: fds[0]}, readMessage
}

// startGopherServer starts a one-shot TCP server on localhost returning body
// for any request and sends the received request line on the returned channel.
func startGopherServer(t *testing.T, body string) (host, port string, requests chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	requests = make(chan string, 4)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4096)
		conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, _ := conn.Read(buf)
		requests <- string(buf[:n])
		conn.Write([]byte(body))
	}()
	host, port, err = net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return host, port, requests
}

func TestFetchGopherMenuEndToEnd(t *testing.T) {
	host, port, requests := startGopherServer(t,
		"iWelcome\tfake\t(NULL)\t0\r\n1Link\t/next\texample.com\t70\r\n")
	replier, readMessage := socketPairReplier(t)
	b := &GeminiBackend{bypassedURLs: map[string]bool{}}

	rawURL := "gopher://" + net.JoinHostPort(host, port) + "/1"
	b.fetchGopherPage(replier, rawURL, 0)

	if req := <-requests; req != "\r\n" {
		t.Errorf("request line = %q, want root selector", req)
	}
	msgType, content := readMessage()
	if msgType != GEMINI_RESPONSE {
		t.Fatalf("message type = %d, want %d", msgType, GEMINI_RESPONSE)
	}
	var resp GeminiResponse
	if err := json.Unmarshal([]byte(content), &resp); err != nil {
		t.Fatalf("response JSON: %v", err)
	}
	if !resp.Success {
		t.Fatalf("response not success: %+v", resp)
	}
	if !strings.Contains(resp.Content, "Welcome") || !strings.Contains(resp.Content, "=> gopher://") {
		t.Errorf("unexpected menu content:\n%s", resp.Content)
	}
	if resp.URL != rawURL {
		t.Errorf("response url = %q, want %q", resp.URL, rawURL)
	}
}

func TestFetchGopherTextFileEndToEnd(t *testing.T) {
	host, port, requests := startGopherServer(t, "hello\r\ngopher\r\n")
	replier, readMessage := socketPairReplier(t)
	b := &GeminiBackend{bypassedURLs: map[string]bool{}}

	b.fetchGopherPage(replier, "gopher://"+net.JoinHostPort(host, port)+"/0/hello.txt", 0)
	if req := <-requests; req != "/hello.txt\r\n" {
		t.Errorf("request line = %q, want /hello.txt", req)
	}
	msgType, content := readMessage()
	if msgType != GEMINI_RESPONSE {
		t.Fatalf("message type = %d", msgType)
	}
	var resp GeminiResponse
	json.Unmarshal([]byte(content), &resp)
	if resp.Content != "hello\ngopher\n" {
		t.Errorf("content = %q", resp.Content)
	}
}

func TestFetchGopherSearchPromptsFirst(t *testing.T) {
	replier, readMessage := socketPairReplier(t)
	b := &GeminiBackend{bypassedURLs: map[string]bool{}}

	b.fetchGopherPage(replier, "gopher://example.com/7/query", 0)
	msgType, content := readMessage()
	if msgType != INPUT_REQUEST {
		t.Fatalf("message type = %d, want INPUT_REQUEST", msgType)
	}
	var req InputRequest
	json.Unmarshal([]byte(content), &req)
	if req.URL != "gopher://example.com/7/query" {
		t.Errorf("input request url = %q", req.URL)
	}
	if !strings.Contains(req.Prompt, "example.com") {
		t.Errorf("prompt = %q", req.Prompt)
	}
}
