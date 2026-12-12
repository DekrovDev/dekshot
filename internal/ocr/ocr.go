// Package ocr wraps the built-in Windows.Media.Ocr engine (WinRT) for text
// recognition on screenshots, with no external OCR runtime or bundled models.
package ocr

import (
	"image"
	"math"
	"strings"

	"github.com/DekrovDev/dekshot/internal/render"
)

// Word is one recognized word in source-image pixel coordinates.
type Word struct {
	Text string
	Rect image.Rectangle
}

// Line is one recognized text line in source-image pixel coordinates.
type Line struct {
	Text  string
	Rect  image.Rectangle
	Words []Word
}

// UnionRect returns the smallest rectangle containing both a and b.
func UnionRect(a, b image.Rectangle) image.Rectangle {
	if a.Dx() <= 0 || a.Dy() <= 0 {
		return b
	}
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return a
	}
	return image.Rect(
		minInt(a.Min.X, b.Min.X),
		minInt(a.Min.Y, b.Min.Y),
		maxInt(a.Max.X, b.Max.X),
		maxInt(a.Max.Y, b.Max.Y),
	)
}

// RasterizeRect converts a floating-point OCR bounding box into an integer
// pixel rectangle clamped to [0,w]x[0,h].
func RasterizeRect(x, y, width, height float64, w, h int) image.Rectangle {
	if width < 0 {
		x += width
		width = -width
	}
	if height < 0 {
		y += height
		height = -height
	}
	return image.Rect(
		clampInt(int(math.Floor(x)), 0, w),
		clampInt(int(math.Floor(y)), 0, h),
		clampInt(int(math.Ceil(x+width)), 0, w),
		clampInt(int(math.Ceil(y+height)), 0, h),
	)
}

// Pad expands every line rectangle by pad pixels on each side, clamped to w×h.
func Pad(lines []Line, w, h, pad int) []Line {
	out := make([]Line, 0, len(lines))
	for _, ln := range lines {
		out = append(out, Line{
			Text: ln.Text,
			Rect: image.Rect(
				clampInt(ln.Rect.Min.X-pad, 0, w),
				clampInt(ln.Rect.Min.Y-pad, 0, h),
				clampInt(ln.Rect.Max.X+pad, 0, w),
				clampInt(ln.Rect.Max.Y+pad, 0, h),
			),
		})
	}
	return out
}

// ToRedactRects converts pixel-space lines into normalized redaction rectangles.
func ToRedactRects(lines []Line, w, h int, mode render.RedactMode) []render.RedactRect {
	if w <= 0 || h <= 0 {
		return nil
	}
	bound := image.Rect(0, 0, w, h)
	out := make([]render.RedactRect, 0, len(lines))
	for _, ln := range lines {
		r := ln.Rect.Intersect(bound)
		if r.Dx() < 2 || r.Dy() < 2 {
			continue
		}
		out = append(out, render.RedactRect{
			X0:   float64(r.Min.X) / float64(w),
			Y0:   float64(r.Min.Y) / float64(h),
			X1:   float64(r.Max.X) / float64(w),
			Y1:   float64(r.Max.Y) / float64(h),
			Mode: mode,
		})
	}
	return out
}

// NormalizeWord lowercases a token and trims surrounding punctuation so
// repeated occurrences of the same value can be matched.
func NormalizeWord(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	return strings.Trim(s, ".,;:!?()[]{}<>\"'`«»")
}

// PropagateDuplicates marks every occurrence of any already-flagged value,
// since repeated text is normally the same secret leaking in several places.
func PropagateDuplicates(words []Word, flags []bool) {
	groups := make(map[string][]int)
	for i, wd := range words {
		if key := NormalizeWord(wd.Text); key != "" {
			groups[key] = append(groups[key], i)
		}
	}
	for _, idxs := range groups {
		if len(idxs) < 2 {
			continue
		}
		any := false
		for _, i := range idxs {
			if flags[i] {
				any = true
				break
			}
		}
		if any {
			for _, i := range idxs {
				flags[i] = true
			}
		}
	}
}

// FlagSensitive marks words that look like secrets or PII. Values adjacent to
// a sensitive keyword ("password:", "token=") are marked too, and multi-word
// card/IBAN/phone groups are marked as a whole.
func FlagSensitive(words []Word) []bool {
	flags := make([]bool, len(words))
	for i, wd := range words {
		flags[i] = IsSensitiveToken(wd.Text)
		if i > 0 && isSensitiveKeyword(words[i-1].Text) && looksLikeValue(wd.Text) {
			flags[i] = true
		}
		// OCR can reorder columns, so a value may precede its "password:"/"token=" label.
		if i+1 < len(words) && isSensitiveKeyword(words[i+1].Text) && looksLikeValue(wd.Text) && hasDigitOrLong(wd.Text) {
			flags[i] = true
		}
	}
	flagMultiWordGroups(words, flags)
	return flags
}

// IsSensitiveToken reports whether a single token looks like a secret or PII.
func IsSensitiveToken(raw string) bool {
	return ClassifyToken(raw) != ""
}

// ClassifyToken returns a short category when a token looks like a secret or
// PII (email, URL, card number, API key, ...), or "" when it looks harmless.
func ClassifyToken(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, ".,;:!?()[]{}<>\"'`«»")
	if len(s) < 3 {
		return ""
	}
	low := strings.ToLower(s)

	if strings.Contains(low, "begin") && strings.Contains(low, "private key") {
		return "private key"
	}
	switch {
	case strings.HasPrefix(low, "sk_live_"), strings.HasPrefix(low, "sk_test_"), strings.HasPrefix(low, "rk_live_"):
		return "Stripe key"
	case strings.HasPrefix(low, "sk-"):
		return "API key (sk-)"
	case strings.HasPrefix(low, "ghp_"), strings.HasPrefix(low, "gho_"), strings.HasPrefix(low, "github_pat_"):
		return "GitHub token"
	case strings.HasPrefix(low, "glpat-"):
		return "GitLab token"
	case strings.HasPrefix(low, "xoxb-"), strings.HasPrefix(low, "xoxp-"), strings.HasPrefix(low, "xapp-"):
		return "Slack token"
	case strings.HasPrefix(low, "akia"), strings.HasPrefix(low, "asia"):
		return "AWS access key"
	case strings.HasPrefix(low, "aiza"):
		return "Google API key"
	case strings.HasPrefix(low, "npm_"):
		return "npm token"
	case strings.HasPrefix(low, "pypi-"):
		return "PyPI token"
	case strings.HasPrefix(low, "hf_"):
		return "Hugging Face token"
	case strings.HasPrefix(low, "dckr_pat_"):
		return "Docker token"
	}
	if strings.HasPrefix(low, "eyj") || (strings.Count(s, ".") == 2 && len(s) >= 20) {
		return "JWT"
	}
	if isEmail(s) {
		return "email"
	}
	if scheme := strings.Index(s, "://"); scheme > 0 {
		if strings.Contains(s[scheme+3:], "@") {
			return "credential in URL"
		}
		return "URL"
	}
	if strings.HasPrefix(low, "www.") {
		return "URL"
	}
	if isIPv4(s) {
		return "IPv4"
	}
	if isMAC(s) {
		return "MAC address"
	}
	if isIPv6(s) {
		return "IPv6"
	}
	if isIBAN(s) {
		return "IBAN"
	}
	if isCard(s) {
		return "card number"
	}
	if isPhone(s) {
		return "phone number"
	}
	if isSensitiveKeyword(s) {
		return "secret label"
	}
	if len(s) >= 16 && isHexToken(s) {
		return "hex token"
	}
	if looksTokenish(s) {
		return "secret-like"
	}
	return ""
}

func looksTokenish(s string) bool {
	if len(s) >= 12 && hasLetterAndDigit(s) && strings.ContainsAny(s, "_-+/=") {
		return true
	}
	if len(s) >= 8 && hasUpperLowerDigit(s) {
		return true
	}
	if len(s) >= 20 && hasUpperAndLower(s) {
		return true
	}
	return false
}

func isEmail(s string) bool {
	at := strings.IndexByte(s, '@')
	return at > 0 && at < len(s)-1 && strings.Contains(s[at+1:], ".") && !strings.ContainsAny(s, " \t")
}

func isCard(s string) bool {
	digits := onlyDigits(s)
	if len(digits) < 13 || len(digits) > 19 || sameDigit(digits) {
		return false
	}
	return luhnValid(digits)
}

func isIBAN(s string) bool {
	compact := strings.ToUpper(strings.NewReplacer(" ", "", "-", "").Replace(s))
	if len(compact) < 15 || len(compact) > 34 {
		return false
	}
	if compact[0] < 'A' || compact[0] > 'Z' || compact[1] < 'A' || compact[1] > 'Z' {
		return false
	}
	if compact[2] < '0' || compact[2] > '9' || compact[3] < '0' || compact[3] > '9' {
		return false
	}
	rem := 0
	for _, r := range compact[4:] + compact[:4] {
		switch {
		case r >= '0' && r <= '9':
			rem = (rem*10 + int(r-'0')) % 97
		case r >= 'A' && r <= 'Z':
			rem = (rem*100 + int(r-'A') + 10) % 97
		default:
			return false
		}
	}
	return rem == 1
}

func isPhone(s string) bool {
	digits := onlyDigits(s)
	if len(digits) < 10 || len(digits) > 15 {
		return false
	}
	seps := strings.Count(s, " ") + strings.Count(s, "-") + strings.Count(s, ".") + strings.Count(s, "(") + strings.Count(s, ")")
	return strings.HasPrefix(s, "+") || strings.ContainsAny(s, "()") || seps >= 2
}

func isMAC(s string) bool {
	sep := byte(':')
	if !strings.Contains(s, ":") {
		sep = '-'
	}
	parts := strings.Split(s, string(sep))
	if len(parts) != 6 {
		return false
	}
	for _, p := range parts {
		if len(p) != 2 || !isHexToken(p) {
			return false
		}
	}
	return true
}

func isIPv6(s string) bool {
	if !strings.Contains(s, ":") || strings.Contains(s, ".") {
		return false
	}
	parts := strings.Split(s, ":")
	if len(parts) < 3 || len(parts) > 8 {
		return false
	}
	nonEmpty := 0
	for _, p := range parts {
		if p == "" {
			continue
		}
		if len(p) > 4 || !isHexToken(p) {
			return false
		}
		nonEmpty++
	}
	return nonEmpty >= 3
}

func classifyGroup(s string) string {
	if isCard(s) {
		return "card number"
	}
	if isIBAN(s) {
		return "IBAN"
	}
	if isPhone(s) {
		return "phone number"
	}
	return ""
}

// flagMultiWordGroups marks runs like "4111 1111 1111 1111" or a spaced IBAN.
func flagMultiWordGroups(words []Word, flags []bool) {
	for i := 0; i < len(words); i++ {
		combined := ""
		for j := i; j < len(words) && j < i+6; j++ {
			if j > i && !isGroupFragment(words[j].Text) {
				break
			}
			combined += words[j].Text + " "
			if j == i {
				continue
			}
			if classifyGroup(combined) != "" {
				for k := i; k <= j; k++ {
					flags[k] = true
				}
			}
		}
	}
}

func isGroupFragment(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 10 {
		return false
	}
	for _, r := range s {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			r == '+' || r == '-' || r == '(' || r == ')' || r == '.' || r == '/' || r == ' ' {
			continue
		}
		return false
	}
	return true
}

func luhnValid(digits string) bool {
	sum := 0
	double := false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
		double = !double
	}
	return sum%10 == 0
}

func onlyDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func sameDigit(digits string) bool {
	if digits == "" {
		return false
	}
	for i := 1; i < len(digits); i++ {
		if digits[i] != digits[0] {
			return false
		}
	}
	return true
}

func hasUpperAndLower(s string) bool {
	var upper, lower bool
	for _, r := range s {
		if r >= 'A' && r <= 'Z' {
			upper = true
		} else if r >= 'a' && r <= 'z' {
			lower = true
		}
	}
	return upper && lower
}

func isSensitiveKeyword(raw string) bool {
	n := strings.ToLower(strings.Trim(raw, ".,;:!?()[]{}<>\"'`«»"))
	n = strings.TrimSuffix(n, "=")
	switch n {
	case "password", "passwd", "pwd", "secret", "token", "auth", "authorization", "bearer",
		"session", "cookie", "credential", "credentials", "apikey", "api_key", "api-key",
		"access_key", "secret_key", "private_key", "client_secret", "access_token", "refresh_token":
		return true
	}
	return strings.Contains(n, "token") || strings.Contains(n, "secret") ||
		strings.Contains(n, "password") || strings.Contains(n, "apikey") || strings.Contains(n, "api_key")
}

func looksLikeValue(s string) bool {
	t := strings.Trim(s, ".,;:!?()[]{}<>\"'`«»")
	if len(t) < 3 {
		return false
	}
	switch strings.ToLower(t) {
	case "the", "and", "for", "with", "this", "that", "from", "your", "you", "not", "is", "are",
		"was", "were", "has", "have", "can", "will", "would", "should", "true", "false", "null",
		"none", "empty", "string", "number", "example":
		return false
	}
	return true
}

// MergeRects merges rectangles that share a line (vertical overlap) and are
// horizontally close, then pads each merged rect and clamps it to w×h.
func MergeRects(rects []image.Rectangle, gap, pad, w, h int) []image.Rectangle {
	groups := make([]image.Rectangle, 0, len(rects))
	for _, r := range rects {
		if r.Dx() > 0 && r.Dy() > 0 {
			groups = append(groups, r)
		}
	}
	for merged := true; merged; {
		merged = false
		for i := 0; i < len(groups) && !merged; i++ {
			for j := i + 1; j < len(groups); j++ {
				if canMergeRects(groups[i], groups[j], gap) {
					groups[i] = UnionRect(groups[i], groups[j])
					groups = append(groups[:j], groups[j+1:]...)
					merged = true
					break
				}
			}
		}
	}
	var out []image.Rectangle
	for _, g := range groups {
		// Scale the margin with the text height: a 40 px heading needs more
		// cover than a 12 px line to hide ascenders, descenders and antialiasing.
		padAll := pad
		if adaptive := g.Dy() / 5; adaptive > padAll {
			padAll = adaptive
		}
		r := image.Rect(
			clampInt(g.Min.X-padAll, 0, w),
			clampInt(g.Min.Y-padAll, 0, h),
			clampInt(g.Max.X+padAll, 0, w),
			clampInt(g.Max.Y+padAll, 0, h),
		)
		if r.Dx() >= 2 && r.Dy() >= 2 {
			out = append(out, r)
		}
	}
	return out
}

func canMergeRects(a, b image.Rectangle, gap int) bool {
	overlap := minInt(a.Max.Y, b.Max.Y) - maxInt(a.Min.Y, b.Min.Y)
	if overlap <= 0 || overlap*2 < minInt(a.Dy(), b.Dy()) {
		return false
	}
	return a.Min.X <= b.Max.X+gap && b.Min.X <= a.Max.X+gap
}

// WordsToRedactRects merges selected words into tight segments and converts
// them into normalized redaction rectangles.
func WordsToRedactRects(words []Word, w, h, pad int, mode render.RedactMode) []render.RedactRect {
	if w <= 0 || h <= 0 {
		return nil
	}
	rects := make([]image.Rectangle, 0, len(words))
	for _, wd := range words {
		rects = append(rects, wd.Rect)
	}
	merged := MergeRects(rects, 6, pad, w, h)
	out := make([]render.RedactRect, 0, len(merged))
	for _, r := range merged {
		out = append(out, render.RedactRect{
			X0:   float64(r.Min.X) / float64(w),
			Y0:   float64(r.Min.Y) / float64(h),
			X1:   float64(r.Max.X) / float64(w),
			Y1:   float64(r.Max.Y) / float64(h),
			Mode: mode,
		})
	}
	return out
}

func hasLetterAndDigit(s string) bool {
	letter, digit := false, false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digit = true
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			letter = true
		}
	}
	return letter && digit
}

func hasUpperLowerDigit(s string) bool {
	var upper, lower, digit bool
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digit = true
		case r >= 'a' && r <= 'z':
			lower = true
		case r >= 'A' && r <= 'Z':
			upper = true
		}
	}
	return upper && lower && digit
}

func hasDigitOrLong(s string) bool {
	if len(s) >= 8 {
		return true
	}
	for _, r := range s {
		if r >= '0' && r <= '9' {
			return true
		}
	}
	return false
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isHexToken(s string) bool {
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func isIPv4(s string) bool {
	parts := strings.Split(s, ".")
	if len(parts) != 4 {
		return false
	}
	for _, p := range parts {
		if p == "" || len(p) > 3 || !allDigits(p) {
			return false
		}
		n := 0
		for _, r := range p {
			n = n*10 + int(r-'0')
		}
		if n > 255 {
			return false
		}
	}
	return true
}

// toBGRA converts NRGBA pixels into tightly packed BGRA with opaque alpha,
// which is what Windows.Media.Ocr expects from a Bgra8 SoftwareBitmap.
func toBGRA(img *image.NRGBA) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := make([]byte, w*h*4)
	j := 0
	for y := 0; y < h; y++ {
		row := img.PixOffset(b.Min.X, b.Min.Y+y)
		for x := 0; x < w; x++ {
			i := row + x*4
			out[j] = img.Pix[i+2]
			out[j+1] = img.Pix[i+1]
			out[j+2] = img.Pix[i]
			out[j+3] = 255
			j += 4
		}
	}
	return out
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
