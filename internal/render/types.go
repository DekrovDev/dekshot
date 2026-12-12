package render

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"
)

// Preset identifies a built-in DekShot styling mode.
type Preset string

const (
	PresetRaw   Preset = "raw"   // Original pixels with optional redactions only.
	PresetCrisp Preset = "crisp" // Rounded corners + 1px hairline border + soft shadow on transparent background.
	PresetCard  Preset = "card"  // Gradient card background + padding + rounded corners + 1px border + shadow.
	PresetFrame Preset = "frame" // Crisp outer colored border + rounded corners + soft shadow.
	PresetGlow  Preset = "glow"  // Colored outer glow + border + rounded corners.
)

// AllPresets defines the cycling order for the 1-click style button.
var AllPresets = []Preset{
	PresetCrisp,
	PresetCard,
	PresetFrame,
	PresetGlow,
	PresetRaw,
}

// ParsePreset normalizes a preset name, defaulting to PresetCrisp.
func ParsePreset(s string) Preset {
	switch strings.TrimSpace(strings.ToLower(s)) {
	case "raw":
		return PresetRaw
	case "crisp":
		return PresetCrisp
	case "card":
		return PresetCard
	case "frame":
		return PresetFrame
	case "glow":
		return PresetGlow
	default:
		return PresetCrisp
	}
}

// NextPreset returns the next preset in AllPresets.
func NextPreset(cur Preset) Preset {
	for i, p := range AllPresets {
		if p == cur {
			return AllPresets[(i+1)%len(AllPresets)]
		}
	}
	return PresetCrisp
}

// RedactMode specifies how a sensitive region is obscured.
type RedactMode string

const (
	RedactPixelate RedactMode = "pixelate"
	RedactBlur     RedactMode = "blur"
	RedactSolid    RedactMode = "solid"
)

// RedactRect represents a sensitive region in normalized [0..1] source-image coordinates.
type RedactRect struct {
	X0   float64    `json:"x0"`
	Y0   float64    `json:"y0"`
	X1   float64    `json:"x1"`
	Y1   float64    `json:"y1"`
	Mode RedactMode `json:"mode"`
}

// Options controls how a screenshot is styled and rendered.
type Options struct {
	Preset        Preset
	Padding       int
	BorderRadius  int
	BorderWidth   int
	BorderColor   color.NRGBA
	GradientStart color.NRGBA
	GradientEnd   color.NRGBA
	AspectRatio   string // "auto", "16:9", "4:3", "1:1"
	ShadowBlur    int
	ShadowAlpha   uint8
	Redacts       []RedactRect
}

// DefaultOptions returns a clean crisp-mode Options struct.
func DefaultOptions() Options {
	return Options{
		Preset:        PresetCrisp,
		Padding:       32,
		BorderRadius:  12,
		BorderWidth:   1,
		BorderColor:   color.NRGBA{R: 0xD4, G: 0xD4, B: 0xD8, A: 0x90},
		GradientStart: color.NRGBA{R: 0x18, G: 0x18, B: 0x1B, A: 0xFF},
		GradientEnd:   color.NRGBA{R: 0x27, G: 0x27, B: 0x2A, A: 0xFF},
		AspectRatio:   "auto",
		ShadowBlur:    18,
		ShadowAlpha:   115,
	}
}

// ParseHexColor parses "#RRGGBB" or "#RRGGBBAA" colors.
func ParseHexColor(s string, fallback color.NRGBA) color.NRGBA {
	s = strings.TrimSpace(strings.TrimPrefix(s, "#"))
	if len(s) == 6 {
		v, err := strconv.ParseUint(s, 16, 32)
		if err != nil {
			return fallback
		}
		return color.NRGBA{
			R: uint8(v >> 16),
			G: uint8((v >> 8) & 0xFF),
			B: uint8(v & 0xFF),
			A: 0xFF,
		}
	}
	if len(s) == 8 {
		v, err := strconv.ParseUint(s, 16, 32)
		if err != nil {
			return fallback
		}
		return color.NRGBA{
			R: uint8(v >> 24),
			G: uint8((v >> 16) & 0xFF),
			B: uint8((v >> 8) & 0xFF),
			A: uint8(v & 0xFF),
		}
	}
	return fallback
}

// FormatLabel returns a short human label for the preset badge.
func (p Preset) Label() string {
	switch p {
	case PresetRaw:
		return "Raw"
	case PresetCrisp:
		return "Crisp"
	case PresetCard:
		return "Card"
	case PresetFrame:
		return "Frame"
	case PresetGlow:
		return "Glow"
	default:
		return fmt.Sprintf("%s", string(p))
	}
}
