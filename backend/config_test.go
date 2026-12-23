package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func setupHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	return home
}

func TestSettingsCreatedInConfigDir(t *testing.T) {
	home := setupHome(t)

	sm, err := NewSettingsManager()
	if err != nil {
		t.Fatalf("NewSettingsManager: %v", err)
	}

	wantFile := filepath.Join(home, ".config", "irilon", "settings.json")
	if sm.settingsFile != wantFile {
		t.Fatalf("settings file = %q, want %q", sm.settingsFile, wantFile)
	}
	info, err := os.Stat(wantFile)
	if err != nil {
		t.Fatalf("stat settings file: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("settings file mode = %v, want 0600", info.Mode().Perm())
	}
	dir, err := os.Stat(filepath.Dir(wantFile))
	if err != nil {
		t.Fatalf("stat config dir: %v", err)
	}
	if dir.Mode().Perm() != 0700 {
		t.Errorf("config dir mode = %v, want 0700", dir.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(home, ".irilon-settings.json")); !os.IsNotExist(err) {
		t.Errorf("legacy settings file should not be created in the home directory")
	}

	s, err := sm.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if s.Homepage != "gemini://geminiprotocol.net/" {
		t.Errorf("default homepage = %q", s.Homepage)
	}
}

func TestSettingsMigratesLegacyFile(t *testing.T) {
	home := setupHome(t)

	legacy := Settings{Padding: 12, TextSize: 22, Homepage: "gemini://example.com/", Bookmarks: []Bookmark{}}
	data, _ := json.MarshalIndent(legacy, "", "  ")
	legacyPath := filepath.Join(home, ".irilon-settings.json")
	if err := os.WriteFile(legacyPath, data, 0644); err != nil {
		t.Fatal(err)
	}

	sm, err := NewSettingsManager()
	if err != nil {
		t.Fatalf("NewSettingsManager: %v", err)
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Errorf("legacy settings file was not moved out of the home directory")
	}
	s, err := sm.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if s.Padding != 12 || s.Homepage != "gemini://example.com/" {
		t.Errorf("migrated settings = %+v", s)
	}
	info, err := os.Stat(filepath.Join(home, ".config", "irilon", "settings.json"))
	if err != nil {
		t.Fatalf("stat migrated settings: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("migrated settings mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestSettingsMigrationKeepsExistingNewFile(t *testing.T) {
	home := setupHome(t)

	configDir := filepath.Join(home, ".config", "irilon")
	if err := os.MkdirAll(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	newFile := filepath.Join(configDir, "settings.json")
	current := Settings{Padding: 77, Bookmarks: []Bookmark{}}
	data, _ := json.Marshal(current)
	if err := os.WriteFile(newFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	legacyData, _ := json.Marshal(Settings{Padding: 5, Bookmarks: []Bookmark{}})
	legacyPath := filepath.Join(home, ".irilon-settings.json")
	if err := os.WriteFile(legacyPath, legacyData, 0644); err != nil {
		t.Fatal(err)
	}

	sm, err := NewSettingsManager()
	if err != nil {
		t.Fatalf("NewSettingsManager: %v", err)
	}
	s, err := sm.LoadSettings()
	if err != nil {
		t.Fatalf("LoadSettings: %v", err)
	}
	if s.Padding != 77 {
		t.Errorf("existing config file was overwritten by legacy file: padding = %d", s.Padding)
	}
}

func TestCertificatesCreatedAndMigrated(t *testing.T) {
	home := setupHome(t)

	legacy := `{"certificates":[{"fingerprint":"abc","commonName":"me"}],"associations":{"example.com":"abc"}}`
	legacyPath := filepath.Join(home, ".gemini-certificates.json")
	if err := os.WriteFile(legacyPath, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}

	cm, err := NewCertificateManager()
	if err != nil {
		t.Fatalf("NewCertificateManager: %v", err)
	}
	wantFile := filepath.Join(home, ".config", "irilon", "certificates.json")
	if cm.assocFilePath != wantFile {
		t.Fatalf("certificates file = %q, want %q", cm.assocFilePath, wantFile)
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Errorf("legacy certificates file was not moved out of the home directory")
	}
	certs, err := cm.ListCertificates()
	if err != nil {
		t.Fatalf("ListCertificates: %v", err)
	}
	if len(certs) != 1 || certs[0].Fingerprint != "abc" {
		t.Errorf("migrated certificates = %+v", certs)
	}
}

func TestConfigDirHonoursXDGConfigHome(t *testing.T) {
	home := setupHome(t)
	xdg := filepath.Join(home, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)

	sm, err := NewSettingsManager()
	if err != nil {
		t.Fatalf("NewSettingsManager: %v", err)
	}
	wantFile := filepath.Join(xdg, "irilon", "settings.json")
	if sm.settingsFile != wantFile {
		t.Fatalf("settings file = %q, want %q", sm.settingsFile, wantFile)
	}
	if _, err := os.Stat(wantFile); err != nil {
		t.Errorf("settings file not created under XDG_CONFIG_HOME: %v", err)
	}
}
