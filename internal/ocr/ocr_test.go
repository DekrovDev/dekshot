package ocr

import (
	"image"
	"testing"

	"github.com/DekrovDev/dekshot/internal/render"
)

func TestRasterizeRect(t *testing.T) {
	cases := []struct {
		name                   string
		x, y, w, h             float64
		limitW, limitH         int
		want                   image.Rectangle
	}{
		{"fractional expands to ceil", 10.2, 20.7, 30.1, 5.2, 100, 100, image.Rect(10, 20, 41, 26)},
		{"clamped to bounds", -5, -5, 200, 200, 100, 80, image.Rect(0, 0, 100, 80)},
		{"negative size normalized", 50, 50, -10, -20, 100, 100, image.Rect(40, 30, 50, 50)},
		{"zero size collapses", 5, 5, 0, 0, 100, 100, image.Rect(5, 5, 5, 5)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RasterizeRect(tc.x, tc.y, tc.w, tc.h, tc.limitW, tc.limitH); got != tc.want {
				t.Fatalf("RasterizeRect = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestUnionRect(t *testing.T) {
	empty := image.Rectangle{}
	a := image.Rect(10, 10, 30, 20)
	b := image.Rect(20, 5, 50, 15)
	if got := UnionRect(empty, a); got != a {
		t.Fatalf("UnionRect(empty, a) = %v, want %v", got, a)
	}
	if got := UnionRect(a, empty); got != a {
		t.Fatalf("UnionRect(a, empty) = %v, want %v", got, a)
	}
	if got, want := UnionRect(a, b), image.Rect(10, 5, 50, 20); got != want {
		t.Fatalf("UnionRect(a, b) = %v, want %v", got, want)
	}
}

func TestPad(t *testing.T) {
	lines := []Line{
		{Text: "middle", Rect: image.Rect(20, 20, 40, 30)},
		{Text: "corner", Rect: image.Rect(0, 0, 10, 10)},
		{Text: "edge", Rect: image.Rect(90, 90, 100, 100)},
	}
	got := Pad(lines, 100, 100, 5)
	want := []image.Rectangle{
		image.Rect(15, 15, 45, 35),
		image.Rect(0, 0, 15, 15),
		image.Rect(85, 85, 100, 100),
	}
	for i := range want {
		if got[i].Rect != want[i] {
			t.Fatalf("Pad[%d] = %v, want %v", i, got[i].Rect, want[i])
		}
		if got[i].Text != lines[i].Text {
			t.Fatalf("Pad[%d] lost text: %q", i, got[i].Text)
		}
	}
}

func TestToRedactRects(t *testing.T) {
	lines := []Line{
		{Rect: image.Rect(0, 0, 50, 25)},   // -> 0,0 .. .5,.25
		{Rect: image.Rect(50, 25, 100, 50)}, // -> .5,.25 .. 1,1
		{Rect: image.Rect(1, 1, 2, 2)},      // too small -> skipped
		{Rect: image.Rect(-10, -10, 20, 20)}, // clamped
	}
	got := ToRedactRects(lines, 100, 50, render.RedactBlur)
	if len(got) != 3 {
		t.Fatalf("got %d rects, want 3: %+v", len(got), got)
	}
	if got[0].X0 != 0 || got[0].Y0 != 0 || got[0].X1 != 0.5 || got[0].Y1 != 0.5 {
		t.Fatalf("unexpected first rect: %+v", got[0])
	}
	if got[1].X0 != 0.5 || got[1].Y1 != 1 {
		t.Fatalf("unexpected second rect: %+v", got[1])
	}
	if got[2].X0 != 0 || got[2].Y0 != 0 || got[2].X1 != 0.2 || got[2].Y1 != 0.4 {
		t.Fatalf("unexpected clamped rect: %+v", got[2])
	}
	for _, r := range got {
		if r.Mode != render.RedactBlur {
			t.Fatalf("mode lost: %+v", r)
		}
	}
	if ToRedactRects(lines, 0, 0, render.RedactBlur) != nil {
		t.Fatal("zero-size image should produce nil")
	}
}

func TestToBGRA(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.Pix[0], img.Pix[1], img.Pix[2], img.Pix[3] = 10, 20, 30, 40
	img.Pix[4], img.Pix[5], img.Pix[6], img.Pix[7] = 50, 60, 70, 80
	got := toBGRA(img)
	want := []byte{30, 20, 10, 255, 70, 60, 50, 255}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("toBGRA[%d] = %d, want %d (all: %v)", i, got[i], want[i], got)
		}
	}
}

func TestIsSensitiveToken(t *testing.T) {
	positive := []string{
		"user@example.com",
		"https://example.dev/cb?token=abc123",
		"www.example.com",
		"192.168.1.10",
		"2001:db8::1",
		"AA:BB:CC:DD:EE:FF",
		"sk-abc123DEF",
		"ghp_abcdefghijklmnop",
		"AKIAIOSFODNN7EXAMPLE",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.c2lnbmF0dXJl",
		"deadbeef12345678",
		"abc123XYZ",
		"abc123XYZ456",
		"4111 1111 1111 1111",
		"GB82 WEST 1234 5698 7654 32",
		"password:",
		"client_secret",
	}
	for _, s := range positive {
		if !IsSensitiveToken(s) {
			t.Errorf("IsSensitiveToken(%q) = false, want true (%q)", s, ClassifyToken(s))
		}
	}
	negative := []string{
		"hello", "Windows", "function", "internationalization", "the",
		"README.md", "config.json", "v1.2.3", "2026-12-12", "C:\\Users\\Pashtet",
		"request", "response", "1234 5678 9012 3456",
	}
	for _, s := range negative {
		if IsSensitiveToken(s) {
			t.Errorf("IsSensitiveToken(%q) = true (%q), want false", s, ClassifyToken(s))
		}
	}

	categories := map[string]string{
		"user@example.com":            "email",
		"192.168.1.10":               "IPv4",
		"4111 1111 1111 1111":        "card number",
		"GB82 WEST 1234 5698 7654 32": "IBAN",
		"ghp_abcdefghijklmnop":       "GitHub token",
	}
	for token, want := range categories {
		if got := ClassifyToken(token); got != want {
			t.Errorf("ClassifyToken(%q) = %q, want %q", token, got, want)
		}
	}
}

func TestChecksums(t *testing.T) {
	cards := map[string]bool{
		"4111111111111111": true,
		"5555555555554444": true,
		"30569309025904":   true,
		"4111111111111112": false,
		"1234567890123456": false,
	}
	for number, want := range cards {
		if got := luhnValid(number); got != want {
			t.Errorf("luhnValid(%q) = %v, want %v", number, got, want)
		}
	}
	ibans := map[string]bool{
		"GB82WEST12345698765432": true,
		"DE89370400440532013000": true,
		"GB82WEST12345698765431": false,
	}
	for iban, want := range ibans {
		if got := isIBAN(iban); got != want {
			t.Errorf("isIBAN(%q) = %v, want %v", iban, got, want)
		}
	}
}

func TestFlagSensitive(t *testing.T) {
	words := []Word{
		{Text: "hello"},
		{Text: "password:"},
		{Text: "hunter2"},
		{Text: "world"},
		{Text: "token="},
		{Text: "abc"},
	}
	got := FlagSensitive(words)
	want := []bool{false, true, true, false, true, true}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("FlagSensitive[%d] (%q) = %v, want %v", i, words[i].Text, got[i], want[i])
		}
	}

	// OCR may put a value before its label; the next-word context must still catch it.
	reordered := []Word{{Text: "abc123XYZ"}, {Text: "SECRET_TOKEN"}}
	if got := FlagSensitive(reordered); !got[0] || !got[1] {
		t.Fatalf("reordered context flags = %v, want both true", got)
	}

	// A card number split into digit groups must be marked as one group.
	card := []Word{{Text: "4111"}, {Text: "1111"}, {Text: "1111"}, {Text: "1111"}}
	if got := FlagSensitive(card); !got[0] || !got[1] || !got[2] || !got[3] {
		t.Fatalf("spaced card flags = %v, want all true", got)
	}
}

func TestMergeRects(t *testing.T) {
	got := MergeRects([]image.Rectangle{
		image.Rect(10, 10, 30, 20),
		image.Rect(35, 10, 50, 20), // close enough -> merges with the first
		image.Rect(100, 10, 120, 20),
		image.Rect(10, 50, 30, 60), // next line -> never merges
	}, 6, 2, 200, 100)
	want := []image.Rectangle{
		image.Rect(8, 8, 52, 22),
		image.Rect(98, 8, 122, 22),
		image.Rect(8, 48, 32, 62),
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("MergeRects[%d] = %v, want %v", i, got[i], want[i])
		}
	}

	clamped := MergeRects([]image.Rectangle{image.Rect(0, 0, 10, 10)}, 6, 5, 12, 12)
	if len(clamped) != 1 || clamped[0] != image.Rect(0, 0, 12, 12) {
		t.Fatalf("clamped = %v, want [0,0,12,12]", clamped)
	}
	if MergeRects(nil, 6, 2, 10, 10) != nil {
		t.Fatal("empty input should produce nil")
	}
}

func TestWordsToRedactRects(t *testing.T) {
	words := []Word{
		{Text: "user@example.com", Rect: image.Rect(10, 20, 110, 40)},
		{Text: "second", Rect: image.Rect(115, 20, 150, 40)}, // merges with the first
		{Text: "elsewhere", Rect: image.Rect(300, 80, 360, 95)},
	}
	got := WordsToRedactRects(words, 400, 100, 2, render.RedactPixelate)
	if len(got) != 2 {
		t.Fatalf("got %d rects, want 2: %+v", len(got), got)
	}
	// pad 2 is raised to height/5 = 4 for the merged 20 px-tall segment.
	if got[0].X0 != 0.015 || got[0].Y0 != 0.16 || got[0].X1 != 0.385 || got[0].Y1 != 0.44 {
		t.Fatalf("unexpected merged rect: %+v", got[0])
	}
	if got[0].Mode != render.RedactPixelate {
		t.Fatalf("mode lost: %+v", got[0])
	}
	if got := WordsToRedactRects(words, 0, 0, 2, render.RedactBlur); got != nil {
		t.Fatalf("zero-size image should produce nil, got %+v", got)
	}
}

func TestNormalizeWord(t *testing.T) {
	cases := map[string]string{
		" Token= ":        "token=",
		"\"hunter2\",":    "hunter2",
		"user@example.com": "user@example.com",
		"":                "",
	}
	for in, want := range cases {
		if got := NormalizeWord(in); got != want {
			t.Errorf("NormalizeWord(%q) = %q, want %q", in, got, want)
		}
	}
	if NormalizeWord("Secret") != NormalizeWord("secret,") {
		t.Error("case and trailing punctuation must not affect duplicate matching")
	}
}

func TestPropagateDuplicates(t *testing.T) {
	words := []Word{
		{Text: "hunter2"}, {Text: "safe"}, {Text: "Hunter2,"}, {Text: "other"},
	}
	flags := []bool{true, false, false, false}
	PropagateDuplicates(words, flags)
	want := []bool{true, false, true, false}
	for i := range want {
		if flags[i] != want[i] {
			t.Fatalf("flags[%d] (%q) = %v, want %v", i, words[i].Text, flags[i], want[i])
		}
	}
}
