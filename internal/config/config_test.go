package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseAndFormatHotkey(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"Ctrl+Shift+X", "Ctrl+Shift+X", false},
		{"ctrl + alt + s", "Ctrl+Alt+S", false},
		{"PrintScreen", "PrintScreen", false},
		{"F9", "F9", false},
		{"Shift+PrintScreen", "Shift+PrintScreen", false},
		{"X", "", true},
		{"Ctrl+UnknownKey", "", true},
		{"none", "", true},
	}

	for _, tc := range cases {
		mods, vk, err := ParseHotkey(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("ParseHotkey(%q) expected error, got mods=%d vk=%d", tc.in, mods, vk)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ParseHotkey(%q) unexpected error: %v", tc.in, err)
		}
		got := FormatHotkey(mods, vk)
		if got != tc.want {
			t.Fatalf("FormatHotkey(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLoadOrCreateAndZeroRecovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")

	// Creates default when missing.
	cfg, err := LoadOrCreate(path)
	if err != nil {
		t.Fatalf("LoadOrCreate missing: %v", err)
	}
	if cfg.Hotkey != "Ctrl+Shift+X" || cfg.RecordHotkey != "Ctrl+Shift+R" || cfg.DefaultPreset != "crisp" || cfg.RecordFPS != 30 || !cfg.RecordShowCursor || !cfg.RecordSystemAudio || !cfg.RecordMicAudio {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	// Supports comments and UTF-8 BOM.
	custom := "\xEF\xBB\xBF# comment\n// another\n{\"hotkey\": \"Alt+Shift+D\", \"default_preset\": \"card\"}\n"
	if err := os.WriteFile(path, []byte(custom), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadOrCreate(path)
	if err != nil {
		t.Fatalf("LoadOrCreate comments: %v", err)
	}
	if cfg.Hotkey != "Alt+Shift+D" || cfg.DefaultPreset != "card" {
		t.Fatalf("unexpected parsed config: %+v", cfg)
	}

	// Recovers cleanly from zeroed file.
	if err := os.WriteFile(path, make([]byte, 64), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadOrCreate(path)
	if err != nil {
		t.Fatalf("LoadOrCreate zero recovery: %v", err)
	}
	if cfg.Hotkey != "Ctrl+Shift+X" {
		t.Fatalf("expected recovered default hotkey, got %q", cfg.Hotkey)
	}
}
