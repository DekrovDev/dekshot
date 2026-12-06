# DekShot

Lightweight native Windows utility (pure Go + Win32 API, zero runtime dependencies): sticky screenshot cards, **zero-dependency screen recording (MP4 H.264 + 1-click GIF)**, corner stack dock, adaptive movable Ghost drag handle, instant OS Drag-and-Drop into any app, secret redaction/blur, and 1-click styling.

**[Download `dekshot.exe` (Windows x64)](https://github.com/DekrovDev/dekshot/releases/latest/download/dekshot.exe)** · **[All Releases](https://github.com/DekrovDev/dekshot/releases/latest)** · **Links:** https://links.dekrov.com

## Quick Start

1. Download the single portable file **[`dekshot.exe`](https://github.com/DekrovDev/dekshot/releases/latest/download/dekshot.exe)** (no installer, no `ffmpeg`, and no Go toolchain required).
2. Run `dekshot.exe` — an icon appears in the system tray.
3. Press **`Ctrl+Shift+X`** for a screenshot (or take a standard `Win+Shift+S` shot), or press **`Ctrl+Shift+R`** to record any screen region or monitor to MP4 / GIF.
   - Change shortcuts anytime via right-click tray icon → **`Change Screenshot Hotkey...`** / **`Change Record Hotkey...`**.

## Features

- **Screen Recording (`Ctrl+Shift+R` default, native H.264 MP4 + AAC audio + 1-click GIF):**
  - Drag any region, click any window (**Follow Window**: isolates the target window via `Windows.Graphics.Capture` with `PrintWindow` fallback so moves, resizes, offscreen drags, and overlapping windows never leak into the video, while the red frame tracks it live), or press **`F`** to record the entire monitor — zero external `ffmpeg` needed (uses native Windows Media Foundation H.264/AAC, WASAPI audio capture, and pure-Go animated GIF).
  - Floating **Ghost control capsule** (`Timer · System Audio Mute · Mic Mute · Pause/Resume · Stop · Cancel`) and red outline stay visible to you while hidden from capture (`WDA_EXCLUDEFROMCAPTURE`). Toggle system sound or microphone live anytime, and press **`Ctrl+Shift+R`** again to stop.
  - When stopped, the recording pins as a sticky card with duration badge: **`Copy File`** (`CF_HDROP` to paste directly into Telegram, Discord, or Explorer), 1-click **`GIF`** export & format toggle, **`Play`**, or drag the card directly into any app.

- **Hotkey screen capture (`Ctrl+Shift+X` default) + automatic `Win+Shift+S` pickup:**
  - Instant screen freeze, smart `DWM` window snapping without Windows 11 drop-shadow bleed, and free-region selection across multi-monitor `PerMonitorV2` DPI setups.
- **Sticky screenshot cards + corner stack dock:**
  - Idle cards show only the clean screenshot with no permanent clutter and **stay on screen** until you explicitly close them (`×`).
  - Taking another screenshot smoothly folds the previous one into a compact **DekShot** corner badge with a counter.
  - Click the badge to smoothly expand all stacked screenshots in the corner; act on every card independently and simultaneously.
  - Return any detached card back into the stack (and reset it to the initial compact width) via **`To Stack`**, dragging it onto the corner badge or another card, or **`Gather All to Stack`** from the tray menu.
- **Adaptive outside drag grip + instant Drag-and-Drop (Firefox Ghost UI style):**
  - Approaching any of the 4 edges spawns a single movable Ghost capsule `3px` outside the card at the cursor position to drag the card around (right-click drag also works).
  - Drag **the screenshot itself** to trigger native Windows OLE Drag-and-Drop (`CF_HDROP`) directly into Telegram, browsers, Figma, Discord, Slack, VS Code, or File Explorer.
  - Resize smoothly from **any of the 4 corners** or by scrolling the **mouse wheel** over the card.
- **Floating outside toolbar & 1-click styling (`Crisp`, `Card`, `Frame`, `Glow`, `Raw`):**
  - The action pill (`Copy`, `Style`, `Blur`, `Save`, `To Stack`, `Close`) floats outside below the screenshot without covering the image.
  - Anti-aliased SDF rounded corners, hairline border, soft shadow, colored frame/glow, or gradient card background with aspect ratio presets (`Auto`, `16:9`, `4:3`, `1:1`).
- **Secret redaction (`Blur`):**
  - Draw rectangles to pixelate or blur tokens, passwords, or emails before copying or sharing.
- **Configurable hotkey:**
  - Change the shortcut directly from the tray (`Change Hotkey...`) or edit `%APPDATA%\dekshot\config.json` (supports combos like `Ctrl+Shift+X`, `PrintScreen`, `F9`, or `none`).

## Build from Source

```powershell
# Run tests
go test -v ./...

# GUI build (no console window)
go build -trimpath -ldflags="-H windowsgui -s -w" -o dekshot.exe .

# Debug build (with console output)
go build -o dekshot-debug.exe .
```

## CLI Mode

```powershell
dekshot-debug.exe --version
dekshot-debug.exe --capture
dekshot-debug.exe --record
dekshot-debug.exe --render input.png --out styled.png --preset card --aspect 16:9
dekshot-debug.exe --to-gif recording.mp4 --out recording.gif
```

## License

MIT
