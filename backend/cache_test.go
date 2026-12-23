package main

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGeminiTargetHost(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"gemini://example.com/", "example.com:1965"},
		{"gemini://example.com:1965/", "example.com:1965"},
		{"gemini://example.com:1966/page", "example.com:1966"},
		{"gemini://[::1]/", "[::1]:1965"},
		{"gemini://[::1]:1965/x", "[::1]:1965"},
	}
	for _, c := range cases {
		u, err := url.Parse(c.raw)
		if err != nil {
			t.Fatalf("parse %q: %v", c.raw, err)
		}
		if got := geminiTargetHost(u); got != c.want {
			t.Errorf("geminiTargetHost(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestImageExtension(t *testing.T) {
	cases := map[string]string{
		"image/png":                ".png",
		"image/jpeg":               ".jpg",
		"image/png; charset=x":     ".png",
		"image/svg+xml":            ".svg",
		"application/octet-stream": ".img",
	}
	for mime, want := range cases {
		if got := imageExtension(mime); got != want {
			t.Errorf("imageExtension(%q) = %q, want %q", mime, got, want)
		}
	}
}

func TestPruneImageCache(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "old.png")
	if err := os.WriteFile(old, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	ancient := time.Now().Add(-30 * 24 * time.Hour)
	if err := os.Chtimes(old, ancient, ancient); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.png", "b.png", "c.png"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	pruneImageCache(dir, 7*24*time.Hour, 2)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Errorf("old cached image was not pruned")
	}
	if len(entries) != 2 {
		t.Errorf("kept %d files, want 2: %v", len(entries), entries)
	}
}
