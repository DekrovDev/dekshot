# DekShot

Ultra-lightweight native Windows screenshot & screen recording utility (pure Go + Win32 API, **`~3 MB` single `.exe`**, **`~1–5 MB` RAM idle**, zero runtime dependencies): sticky screenshot cards, **zero-dependency screen & window recording (MP4 H.264 + AAC + 1-click GIF)**, isolated **Follow Window** capture, corner stack dock, adaptive Ghost drag handles, instant OS Drag-and-Drop into any app, secret redaction/blur, and 1-click styling.

**[Download `dekshot.exe` (Windows x64)](https://github.com/DekrovDev/dekshot/releases/latest/download/dekshot.exe)** · **[All Releases](https://github.com/DekrovDev/dekshot/releases/latest)** · **Links:** https://links.dekrov.com

## Why DekShot? (~5 MB RAM vs. Windows Snipping Tool)

Built directly on Win32, GDI, DWM, WASAPI, Windows Graphics Capture, and Media Foundation — **no Electron, no WebView2, no WinUI 3 runtime, and no external `ffmpeg`**.

| Metric | **DekShot v0.2.1** *(measured on Windows 11)* | **Windows Snipping Tool** *(WinUI 3 reference)* | Advantage |
| :--- | :--- | :--- | :--- |
| **Idle / Tray RAM (Working Set)** | **`0.73–4.95 MB`** (`4.95 MB` active tray, `14.62 MB` Private) | `~30–150 MB` (`ScreenClippingHost.exe` background) · `0 MB` only if never opened | **~6–30× less RAM in background** |
| **Active Capture / Recording UI** | Spikes only during capture/encode, then auto-trims back | `~150–300+ MB` (`SnippingTool.exe` editor/recorder) | **Fractional memory footprint** |
| **Idle CPU** | **`0%`** (`0.03 s` total on idle tray) | Background WinUI / OCR host overhead | **Zero idle drain** |
| **Distribution** | **1 portable `.exe` (`3.0 MB` release build)** | AppX (`181` files) + shared Windows App SDK runtimes | **Drop-in portable binary** |

> **Why it stays tiny:** after closing overlays or collapsing cards, DekShot releases temporary capture buffers, compacts runtime memory, and trims its working set — keeping instant hotkey responsiveness and your screenshot stack ready in tray for ~`5 MB`.

## Quick Start

1. Download the single portable file **[`dekshot.exe`](https://github.com/DekrovDev/dekshot/releases/latest/download/dekshot.exe)** (no installer, no `ffmpeg`, and no Go toolchain required).
2. Run `dekshot.exe` — an icon appears in the system tray.
3. Press **`Ctrl+Shift+X`** for a screenshot (or take a standard `Win+Shift+S` shot), or press **`Ctrl+Shift+R`** to record any region, monitor, or isolated window to **MP4 / GIF**.
   - Change shortcuts anytime via right-click tray icon → **`Change Screenshot Hotkey...`** / **`Change Record Hotkey...`**.

## Features

- **Screen & Window Recording (`Ctrl+Shift+R` default — native H.264 MP4 + AAC audio + 1-click GIF):**
  - Drag any region, click any window (**Follow Window**: isolates the target window via `Windows.Graphics.Capture` with `PrintWindow` fallback so moves, resizes, offscreen drags, and overlapping windows never leak into the video, while the red frame tracks it live), or press **`F`** to record the entire monitor — zero external `ffmpeg` needed (uses native Windows Media Foundation H.264/AAC, WASAPI loopback + mic audio, and pure-Go animated GIF).
  - Floating **Ghost control capsule** (`Timer · System Audio Mute · Mic Mute · Pause/Resume · Stop · Cancel`) and recording border stay visible to you while remaining completely invisible in the recording (`WDA_EXCLUDEFROMCAPTURE`). Toggle system sound or microphone live anytime, and press **`Ctrl+Shift+R`** again to stop.
  - When stopped, the recording pins as a sticky card with a duration badge: **`Copy File`** (`CF_HDROP` to paste directly into Telegram, Discord, or Explorer), 1-click **`GIF`** export & format toggle, **`Play`**, **`Save`**, or drag the card directly into any app.

- **Instant Screen Capture (`Ctrl+Shift+X` default) + Automatic `Win+Shift+S` Pickup:**
  - Instant screen freeze, smart `DWM` window snapping without Windows 11 drop-shadow bleed, and free-region selection across multi-monitor `PerMonitorV2` DPI setups.

- **Sticky Screenshot Cards + Corner Stack Dock:**
  - Idle cards show only the clean screenshot with no permanent UI clutter and **stay on screen** until you explicitly close them (`×`).
  - Taking another screenshot smoothly folds the previous one into a compact **DekShot** corner badge with a counter.
  - Click the badge to smoothly expand all stacked screenshots in the corner and work with every card independently and simultaneously.
  - Return any detached card back into the stack (and reset it to the initial compact width) via **`To Stack`**, dragging it onto the corner badge or another card, or **`Gather All to Stack`** from the tray menu.

- **Adaptive Outside Drag Grip + Instant OS Drag-and-Drop (Firefox Ghost UI style):**
  - Approaching any of the 4 edges spawns a single movable Ghost capsule `3px` outside the card at the cursor position to reposition the card cleanly (right-click drag also works).
  - Drag **the screenshot or recording card itself** to trigger native Windows OLE Drag-and-Drop (`CF_HDROP`) directly into Telegram, browsers, Figma, Discord, Slack, VS Code, or File Explorer.
  - Resize smoothly from **any of the 4 corners** or by scrolling the **mouse wheel** over the card.

- **Floating Outside Toolbar & 1-Click Styling (`Crisp`, `Card`, `Frame`, `Glow`, `Raw`):**
  - The action pill (`Copy`, `Style`, `Blur`, `Save`, `To Stack`, `Close`) floats outside below the screenshot without covering the image.
  - Anti-aliased SDF rounded corners, hairline border, soft shadow, colored frame/glow, or gradient card background with aspect ratio presets (`Auto`, `16:9`, `4:3`, `1:1`).

- **Secret Redaction (`Solid` / `Blur` / `Pixelate`) + One-Click Text Detection:**
  - Draw rectangles directly over tokens, passwords, keys, or emails before copying or sharing. **`Solid`** (fully opaque fill) is the default and the only irreversible mode: blur and pixelation are cosmetic and can be reversed with tools like Depix/Unredacter.
  - **`Detect Text`** runs the built-in Windows OCR engine (`Windows.Media.Ocr` — no bundled models, no extra runtime) and outlines every recognized **word**. Suspicious tokens are pre-selected while normal prose stays untouched: emails, URLs and credentials-in-URLs, IPv4/IPv6/MAC, phone numbers, card numbers (Luhn-checked), IBANs (mod-97 checked), JWTs, PEM private keys, and vendor keys (`sk-`, Stripe, GitHub, GitLab, Slack, AWS, Google, npm, PyPI, Hugging Face), plus values after `password:` / `token=`.
  - Click a word to toggle it, **drag** across words to select or deselect a whole run, hover to see what OCR read and its category, then use **`All` / `None` / `Suspects`** and **`Apply (N)`** (or `Done`). Adjacent selected words are merged into one tight solid segment, and the result is re-OCR'd after applying to warn if anything is still readable. Repeated values (the same secret in several places) are matched as a group, and the hover label shows how many occurrences exist (`×N`). Runs fully locally; exports are freshly re-encoded PNGs with no EXIF or trailing data.
  - After `Done`, DekShot asks whether to **delete the original screenshot**: `Delete original` wipes the in-memory source and compressed backup, replaces the card with the already-redacted image (so the redaction can no longer be cleared or undone), and clears the clipboard copy if it still holds the original. `Keep original` leaves the redaction editable.
  - **Zoom & pan:** the mouse wheel zooms around the cursor (1×–8×) and dragging with the middle mouse button pans while zoomed in, so single words and thin characters can be inspected and clicked precisely.

- **Configurable Hotkeys & Ultra-Low Footprint:**
  - Change screenshot or recording shortcuts directly from the tray (**`Change Screenshot Hotkey...`** / **`Change Record Hotkey...`**) or edit `%APPDATA%\dekshot\config.json` (supports combos like `Ctrl+Shift+X`, `Ctrl+Shift+R`, `PrintScreen`, `F9`, or `none`).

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
dekshot-debug.exe --ocr input.png
dekshot-debug.exe --redact-text input.png --out redacted.png --redact-mode solid
dekshot-debug.exe --redact-text input.png --out redacted.png --suspects
dekshot-debug.exe --to-gif recording.mp4 --out recording.gif
```

## License

MIT
