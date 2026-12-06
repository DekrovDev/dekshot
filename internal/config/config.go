package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const headerComment = `# DekShot config.
# hotkey examples: "Ctrl+Shift+X", "Alt+Shift+S", "PrintScreen", "F9", or "none" to disable.
# record_hotkey examples: "Ctrl+Shift+R", "Alt+Shift+R", "F10", or "none" to disable.
# default_preset: "crisp" | "card" | "frame" | "glow" | "raw"
# aspect_ratio: "auto" | "16:9" | "4:3" | "1:1"
`

// Config stores persistent user settings for DekShot.
type Config struct {
	Hotkey           string `json:"hotkey"`
	RecordHotkey     string `json:"record_hotkey"`
	WatchClipboard   bool   `json:"watch_clipboard"`
	DefaultPreset    string `json:"default_preset"`
	SaveDir          string `json:"save_dir"`
	RecordSaveDir    string `json:"record_save_dir"`
	RecordFPS         int    `json:"record_fps"`
	RecordBitrateKbps int    `json:"record_bitrate_kbps"`
	RecordGIFFPS      int    `json:"record_gif_fps"`
	RecordGIFWidth    int    `json:"record_gif_width"`
	RecordShowCursor  bool   `json:"record_show_cursor"`
	RecordSystemAudio bool   `json:"record_system_audio"`
	RecordMicAudio    bool   `json:"record_mic_audio"`
	CardWidth         int    `json:"card_width"`
	Padding          int    `json:"padding"`
	BorderRadius     int    `json:"border_radius"`
	BorderWidth      int    `json:"border_width"`
	BorderColor      string `json:"border_color"`
	GradientStart    string `json:"gradient_start"`
	GradientEnd      string `json:"gradient_end"`
	AspectRatio      string `json:"aspect_ratio"`
	AutoCopyCapture  bool   `json:"auto_copy_capture"`
}

// DefaultConfig returns sensible out-of-the-box settings.
func DefaultConfig() Config {
	saveDir := "DekShot"
	recSaveDir := "DekShot"
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		saveDir = filepath.Join(home, "Pictures", "DekShot")
		recSaveDir = filepath.Join(home, "Videos", "DekShot")
	}
	return Config{
		Hotkey:           "Ctrl+Shift+X",
		RecordHotkey:     "Ctrl+Shift+R",
		WatchClipboard:   true,
		DefaultPreset:    "crisp",
		SaveDir:          saveDir,
		RecordSaveDir:    recSaveDir,
		RecordFPS:        30,
		RecordGIFFPS:     12,
		RecordGIFWidth:    800,
		RecordShowCursor:  true,
		RecordSystemAudio: true,
		RecordMicAudio:    true,
		CardWidth:         175,
		Padding:          32,
		BorderRadius:     12,
		BorderWidth:      1,
		BorderColor:      "#D4D4D8",
		GradientStart:    "#18181B",
		GradientEnd:      "#27272A",
		AspectRatio:      "auto",
		AutoCopyCapture:  false,
	}
}

// DefaultPath resolves config.json next to executable if present, otherwise %APPDATA%\dekshot\config.json.
func DefaultPath() string {
	if exe, err := os.Executable(); err == nil {
		local := filepath.Join(filepath.Dir(exe), "config.json")
		if _, err := os.Stat(local); err == nil {
			return local
		}
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil || cfgDir == "" {
		return "config.json"
	}
	return filepath.Join(cfgDir, "dekshot", "config.json")
}

// LoadOrCreate reads config from path, creating or recovering it cleanly if missing or zeroed.
func LoadOrCreate(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			_ = Save(path, cfg)
			return cfg, nil
		}
		return cfg, err
	}
	if len(data) == 0 || isAllZeroBytes(data) {
		_ = Save(path, cfg)
		return cfg, nil
	}
	if err := json.Unmarshal(stripComments(data), &cfg); err != nil {
		return cfg, err
	}
	cfg = normalize(cfg)
	return cfg, nil
}

// Save writes config atomically with a helpful header comment.
func Save(path string, cfg Config) error {
	cfg = normalize(cfg)
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	payload := append([]byte(headerComment), raw...)
	payload = append(payload, '\n')

	tmp, err := os.CreateTemp(dir, "config-*.tmp")
	if err != nil {
		return os.WriteFile(path, payload, 0o600)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	_ = tmp.Sync()
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

func normalize(cfg Config) Config {
	def := DefaultConfig()
	if cfg.DefaultPreset == "" {
		cfg.DefaultPreset = def.DefaultPreset
	}
	if cfg.SaveDir == "" {
		cfg.SaveDir = def.SaveDir
	}
	if cfg.RecordHotkey == "" {
		cfg.RecordHotkey = def.RecordHotkey
	}
	if cfg.RecordSaveDir == "" {
		cfg.RecordSaveDir = def.RecordSaveDir
	}
	if cfg.RecordFPS < 10 || cfg.RecordFPS > 60 {
		cfg.RecordFPS = def.RecordFPS
	}
	if cfg.RecordBitrateKbps < 0 || cfg.RecordBitrateKbps > 50000 {
		cfg.RecordBitrateKbps = 0
	}
	if cfg.RecordGIFFPS < 5 || cfg.RecordGIFFPS > 24 {
		cfg.RecordGIFFPS = def.RecordGIFFPS
	}
	if cfg.RecordGIFWidth < 240 || cfg.RecordGIFWidth > 1920 {
		cfg.RecordGIFWidth = def.RecordGIFWidth
	}
	if cfg.CardWidth < 100 || cfg.CardWidth > 680 {
		cfg.CardWidth = def.CardWidth
	}
	if cfg.Padding < 0 || cfg.Padding > 160 {
		cfg.Padding = def.Padding
	}
	if cfg.BorderRadius < 0 || cfg.BorderRadius > 48 {
		cfg.BorderRadius = def.BorderRadius
	}
	if cfg.BorderWidth < 0 || cfg.BorderWidth > 24 {
		cfg.BorderWidth = def.BorderWidth
	}
	if cfg.BorderColor == "" {
		cfg.BorderColor = def.BorderColor
	}
	if cfg.GradientStart == "" {
		cfg.GradientStart = def.GradientStart
	}
	if cfg.GradientEnd == "" {
		cfg.GradientEnd = def.GradientEnd
	}
	if cfg.AspectRatio == "" {
		cfg.AspectRatio = def.AspectRatio
	}
	return cfg
}

func stripComments(data []byte) []byte {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	lines := strings.Split(string(data), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
			continue
		}
		out = append(out, line)
	}
	return []byte(strings.Join(out, "\n"))
}

func isAllZeroBytes(data []byte) bool {
	for _, b := range data {
		if b != 0 {
			return false
		}
	}
	return true
}

// IsHotkeyDisabled reports whether spec explicitly disables the global shortcut.
func IsHotkeyDisabled(spec string) bool {
	s := strings.TrimSpace(strings.ToLower(spec))
	return s == "" || s == "none" || s == "off" || s == "disabled"
}

// Win32 modifier constants matching RegisterHotKey.
const (
	ModAlt      uint32 = 0x0001
	ModControl  uint32 = 0x0002
	ModShift    uint32 = 0x0004
	ModWin      uint32 = 0x0008
	ModNoRepeat uint32 = 0x4000
)

// ParseHotkey parses a shortcut string such as "Ctrl+Shift+X", "PrintScreen", or "Alt+F9".
func ParseHotkey(spec string) (mods uint32, vk uint32, err error) {
	if IsHotkeyDisabled(spec) {
		return 0, 0, errors.New("hotkey is disabled")
	}
	parts := strings.Split(spec, "+")
	for _, raw := range parts {
		p := strings.TrimSpace(strings.ToUpper(raw))
		if p == "" {
			continue
		}
		switch p {
		case "CTRL", "CONTROL":
			mods |= ModControl
		case "ALT", "MENU":
			mods |= ModAlt
		case "SHIFT":
			mods |= ModShift
		case "WIN", "SUPER", "META":
			mods |= ModWin
		case "PRINTSCREEN", "PRTSC", "PRTSCN", "SNAPSHOT":
			vk = 0x2C // VK_SNAPSHOT
		case "INSERT", "INS":
			vk = 0x2D
		case "HOME":
			vk = 0x24
		case "END":
			vk = 0x23
		case "SPACE":
			vk = 0x20
		case "F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10", "F11", "F12":
			var n uint32
			_, _ = fmt.Sscanf(p, "F%d", &n)
			vk = 0x70 + (n - 1)
		default:
			if len(p) == 1 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= '0' && p[0] <= '9')) {
				vk = uint32(p[0])
			} else {
				return 0, 0, fmt.Errorf("unknown hotkey token %q", raw)
			}
		}
	}
	if vk == 0 {
		return 0, 0, fmt.Errorf("missing key in hotkey %q", spec)
	}
	// Require at least one modifier unless it's a dedicated key like PrintScreen or F1..F12.
	isStandalone := vk == 0x2C || (vk >= 0x70 && vk <= 0x7B)
	if mods == 0 && !isStandalone {
		return 0, 0, fmt.Errorf("hotkey %q requires a modifier (Ctrl/Alt/Shift/Win)", spec)
	}
	return mods, vk, nil
}

// FormatHotkey converts Win32 modifiers + virtual key back into canonical string form.
func FormatHotkey(mods, vk uint32) string {
	var parts []string
	if mods&ModControl != 0 {
		parts = append(parts, "Ctrl")
	}
	if mods&ModAlt != 0 {
		parts = append(parts, "Alt")
	}
	if mods&ModShift != 0 {
		parts = append(parts, "Shift")
	}
	if mods&ModWin != 0 {
		parts = append(parts, "Win")
	}
	key := vkName(vk)
	if key == "" {
		return ""
	}
	parts = append(parts, key)
	return strings.Join(parts, "+")
}

func vkName(vk uint32) string {
	switch {
	case vk == 0x2C:
		return "PrintScreen"
	case vk == 0x2D:
		return "Insert"
	case vk == 0x24:
		return "Home"
	case vk == 0x23:
		return "End"
	case vk == 0x20:
		return "Space"
	case vk >= 0x70 && vk <= 0x7B:
		return fmt.Sprintf("F%d", vk-0x70+1)
	case (vk >= 'A' && vk <= 'Z') || (vk >= '0' && vk <= '9'):
		return string(rune(vk))
	default:
		return ""
	}
}
