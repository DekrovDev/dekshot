package main

import (
	"flag"
	"fmt"
	"image/png"
	"os"

	"github.com/DekrovDev/dekshot/internal/config"
	"github.com/DekrovDev/dekshot/internal/record"
	"github.com/DekrovDev/dekshot/internal/render"
	"github.com/DekrovDev/dekshot/internal/win"
)

const version = "0.2.0"

func main() {
	captureFlag := flag.Bool("capture", false, "Open capture overlay immediately")
	recordFlag := flag.Bool("record", false, "Open screen recording region overlay immediately")
	renderInFlag := flag.String("render", "", "CLI mode: input PNG file path to style and export")
	gifInFlag := flag.String("to-gif", "", "CLI mode: input MP4 file path to convert to animated GIF")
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

	if err := win.RunApp(cfg, cfgPath, *captureFlag, *recordFlag); err != nil {
		fmt.Fprintf(os.Stderr, "DekShot startup error: %v\n", err)
		os.Exit(1)
	}
}

func runCLIRender(cfg config.Config, inPath, outPath, preset string, padding, radius, bw int, bColor, aspect string) error {
	if outPath == "" {
		return fmt.Errorf("--out is required with --render")
	}
	f, err := os.Open(inPath)
	if err != nil {
		return err
	}
	src, err := png.Decode(f)
	_ = f.Close()
	if err != nil {
		return fmt.Errorf("decode %s: %w", inPath, err)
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
