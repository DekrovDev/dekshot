package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/png"
	"os"
	"strings"

	"github.com/DekrovDev/dekshot/internal/config"
	"github.com/DekrovDev/dekshot/internal/ocr"
	"github.com/DekrovDev/dekshot/internal/record"
	"github.com/DekrovDev/dekshot/internal/render"
	"github.com/DekrovDev/dekshot/internal/win"
)

const version = "0.2.1"

func main() {
	captureFlag := flag.Bool("capture", false, "Open capture overlay immediately")
	recordFlag := flag.Bool("record", false, "Open screen recording region overlay immediately")
	renderInFlag := flag.String("render", "", "CLI mode: input PNG file path to style and export")
	gifInFlag := flag.String("to-gif", "", "CLI mode: input MP4 file path to convert to animated GIF")
	ocrInFlag := flag.String("ocr", "", "CLI mode: input PNG file path to recognize text and print lines as JSON")
	redactTextFlag := flag.String("redact-text", "", "CLI mode: input PNG file path to auto-redact all recognized text")
	redactModeFlag := flag.String("redact-mode", "solid", "Redaction mode for --redact-text: solid, pixelate or blur")
	suspectsFlag := flag.Bool("suspects", false, "With --redact-text: only redact sensitive-looking tokens (emails, keys, IPs, ...)")
	renderOutFlag := flag.String("out", "", "CLI mode: output PNG or GIF file path")
	presetFlag := flag.String("preset", "", "Style preset: crisp, card, frame, glow, raw")
	paddingFlag := flag.Int("padding", -1, "Card padding in px")
	radiusFlag := flag.Int("radius", -1, "Corner radius in px")
	borderWidthFlag := flag.Int("border-width", -1, "Outer border width for frame/glow presets")
	borderColorFlag := flag.String("border-color", "", "Outer border hex color (#RRGGBB)")
	aspectFlag := flag.String("aspect", "", "Card aspect ratio: auto, 16:9, 4:3, 1:1")
	configFlag := flag.String("config", "", "Custom config.json path")
	versionFlag := flag.Bool("version", false, "Print DekShot version and exit")
	flag.Parse()

	if *versionFlag {
		fmt.Printf("DekShot %s\n", version)
		return
	}

	cfgPath := *configFlag
	if cfgPath == "" {
		cfgPath = config.DefaultPath()
	}
	cfg, err := config.LoadOrCreate(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "DekShot config error (%s): %v\n", cfgPath, err)
		os.Exit(1)
	}

	if *renderInFlag != "" {
		if err := runCLIRender(cfg, *renderInFlag, *renderOutFlag, *presetFlag, *paddingFlag, *radiusFlag, *borderWidthFlag, *borderColorFlag, *aspectFlag); err != nil {
			fmt.Fprintf(os.Stderr, "Render error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *gifInFlag != "" {
		if *renderOutFlag == "" {
			fmt.Fprintf(os.Stderr, "--out is required with --to-gif\n")
			os.Exit(1)
		}
		if err := record.ExportMP4ToGIF(*gifInFlag, *renderOutFlag, cfg.RecordGIFFPS, cfg.RecordGIFWidth); err != nil {
			fmt.Fprintf(os.Stderr, "GIF export error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *ocrInFlag != "" {
		img, err := decodePNGFile(*ocrInFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "OCR error: %v\n", err)
			os.Exit(1)
		}
		lines, err := ocr.Recognize(img)
		if err != nil {
			fmt.Fprintf(os.Stderr, "OCR error: %v\n", err)
			os.Exit(1)
		}
		type wordJSON struct {
			Text     string `json:"text"`
			Category string `json:"category,omitempty"`
			X        int    `json:"x"`
			Y        int    `json:"y"`
			W        int    `json:"w"`
			H        int    `json:"h"`
		}
		type lineJSON struct {
			Text  string     `json:"text"`
			X     int        `json:"x"`
			Y     int        `json:"y"`
			W     int        `json:"w"`
			H     int        `json:"h"`
			Words []wordJSON `json:"words,omitempty"`
		}
		out := make([]lineJSON, 0, len(lines))
		for _, ln := range lines {
			words := make([]wordJSON, 0, len(ln.Words))
			for _, wd := range ln.Words {
				words = append(words, wordJSON{Text: wd.Text, Category: ocr.ClassifyToken(wd.Text), X: wd.Rect.Min.X, Y: wd.Rect.Min.Y, W: wd.Rect.Dx(), H: wd.Rect.Dy()})
			}
			out = append(out, lineJSON{Text: ln.Text, X: ln.Rect.Min.X, Y: ln.Rect.Min.Y, W: ln.Rect.Dx(), H: ln.Rect.Dy(), Words: words})
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(struct {
			Lines []lineJSON `json:"lines"`
		}{out}); err != nil {
			fmt.Fprintf(os.Stderr, "OCR output error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *redactTextFlag != "" {
		if *renderOutFlag == "" {
			fmt.Fprintf(os.Stderr, "--out is required with --redact-text\n")
			os.Exit(1)
		}
		img, err := decodePNGFile(*redactTextFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Redact error: %v\n", err)
			os.Exit(1)
		}
		lines, err := ocr.Recognize(img)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Redact error: %v\n", err)
			os.Exit(1)
		}
		w, h := img.Bounds().Dx(), img.Bounds().Dy()
		mode := render.RedactSolid
		switch {
		case strings.EqualFold(*redactModeFlag, "blur"):
			mode = render.RedactBlur
		case strings.EqualFold(*redactModeFlag, "pixelate"):
			mode = render.RedactPixelate
		}
		var rects []render.RedactRect
		if *suspectsFlag {
			var allWords []ocr.Word
			var flags []bool
			for _, ln := range lines {
				allWords = append(allWords, ln.Words...)
				flags = append(flags, ocr.FlagSensitive(ln.Words)...)
			}
			ocr.PropagateDuplicates(allWords, flags)
			words := make([]ocr.Word, 0)
			for i, wd := range allWords {
				if flags[i] {
					words = append(words, wd)
				}
			}
			rects = ocr.WordsToRedactRects(words, w, h, 3, mode)
		} else {
			lines = ocr.Pad(lines, w, h, 3)
			rects = ocr.ToRedactRects(lines, w, h, mode)
		}
		render.ApplyRedacts(img, rects)
		outFile, err := os.Create(*renderOutFlag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Redact error: %v\n", err)
			os.Exit(1)
		}
		if err := png.Encode(outFile, img); err != nil {
			_ = outFile.Close()
			fmt.Fprintf(os.Stderr, "Redact error: %v\n", err)
			os.Exit(1)
		}
		if err := outFile.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "Redact error: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Redacted %d text segment(s) into %s\n", len(rects), *renderOutFlag)
		return
	}

	if err := win.RunApp(cfg, cfgPath, *captureFlag, *recordFlag); err != nil {
		fmt.Fprintf(os.Stderr, "DekShot startup error: %v\n", err)
		os.Exit(1)
	}
}

func decodePNGFile(path string) (*image.NRGBA, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	src, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	return render.CloneNRGBA(src), nil
}

func runCLIRender(cfg config.Config, inPath, outPath, preset string, padding, radius, bw int, bColor, aspect string) error {
	if outPath == "" {
		return fmt.Errorf("--out is required with --render")
	}
	src, err := decodePNGFile(inPath)
	if err != nil {
		return err
	}

	opts := render.DefaultOptions()
	opts.Preset = render.ParsePreset(cfg.DefaultPreset)
	opts.Padding = cfg.Padding
	opts.BorderRadius = cfg.BorderRadius
	opts.BorderWidth = cfg.BorderWidth
	opts.BorderColor = render.ParseHexColor(cfg.BorderColor, opts.BorderColor)
	opts.GradientStart = render.ParseHexColor(cfg.GradientStart, opts.GradientStart)
	opts.GradientEnd = render.ParseHexColor(cfg.GradientEnd, opts.GradientEnd)
	opts.AspectRatio = cfg.AspectRatio

	if preset != "" {
		opts.Preset = render.ParsePreset(preset)
	}
	if padding >= 0 {
		opts.Padding = padding
	}
	if radius >= 0 {
		opts.BorderRadius = radius
	}
	if bw >= 0 {
		opts.BorderWidth = bw
	}
	if bColor != "" {
		opts.BorderColor = render.ParseHexColor(bColor, opts.BorderColor)
	}
	if aspect != "" {
		opts.AspectRatio = aspect
	}

	outImg := render.Render(src, opts)
	outFile, err := os.Create(outPath)
	if err != nil {
		return err
	}
	if err := png.Encode(outFile, outImg); err != nil {
		_ = outFile.Close()
		return err
	}
	return outFile.Close()
}
