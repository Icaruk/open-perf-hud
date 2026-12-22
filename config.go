package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Overlay config (config.json next to the exe).
type Config struct {
	Corner      int     `json:"corner"`      // 0=top-left 1=top-right 2=bottom-left 3=bottom-right
	Monitor     int     `json:"monitor"`     // 0=focused window's monitor, 1..N=that monitor
	Margin      string  `json:"margin"`      // none|xs|sm|md|lg
	Opacity     uint8   `json:"opacity"`     // 0-255
	FontSize    string  `json:"fontSize"`    // xs|sm|md|lg
	Orientation string  `json:"orientation"` // vertical|horizontal
	Metrics     Metrics `json:"metrics"`     // which lines the overlay shows
	BgOpacity   int     `json:"bgOpacity"`   // 0-100 (%), opacity of the background only
	TextColor   string  `json:"textColor"`   // text color (colorOpts)
	Outline     string  `json:"outline"`     // none|thin|thick, contrast ring
	InnerMargin string  `json:"innerMargin"` // none|xs|sm|md|lg, inner padding
	Spacing     string  `json:"spacing"`     // none|xs|sm|md|lg, gap between lines
	OffLeft     offset  `json:"offsetLeft"`  // extra px from the left edge (0 = none)
	OffRight    offset  `json:"offsetRight"` // extra px from the right edge
	OffTop      offset  `json:"offsetTop"`   // extra px from the top edge
	OffBottom   offset  `json:"offsetBottom"`
	RefreshMs   uint32  `json:"refreshMs"` // overlay refresh rate
	Hotkey      string  `json:"hotkey"`    // "CTRL+SHIFT+O"

	HideWhenIdle   bool     `json:"hideWhenIdle"`   // auto-hide on/off
	HideBelowFPS   int      `json:"hideBelowFps"`   // hide while the focused app draws fewer FPS than this
	HideExclusions []string `json:"hideExclusions"` // exe names (no ".exe") the overlay never shows on
	TempWarn       int      `json:"tempWarn"`       // GPU temperature (°C) the temp value turns red at
}

// Temperature warning range and default; n/a never alerts.
const (
	tempMin, tempMax, tempWarnDefault = 30, 120, 85
)

// Auto-hide FPS threshold range and default.
const (
	hideFPSMin, hideFPSMax, hideFPSDefault = 1, 400, 15
)

// Metrics: per-metric toggles (tray menu ▸ Metrics).
type Metrics struct {
	Name    bool `json:"name"` // name of the focused executable
	FPS     bool `json:"fps"`
	API     bool `json:"api"` // graphics API of the focused game (DX9/DX11/…)
	CPUPct  bool `json:"cpuPct"`
	GPUPct  bool `json:"gpuPct"`
	GPUTemp bool `json:"gpuTemp"` // °C via NVML (NVIDIA)
	VRAMPct bool `json:"vramPct"`
	VRAMGB  bool `json:"vramGB"`
	RAMPct  bool `json:"ramPct"`
	RAMGB   bool `json:"ramGB"`
}

var metricLabels = []string{"Executable name", "FPS", "Graphics API", "CPU %", "GPU %", "GPU temp", "VRAM %", "VRAM GB", "RAM %", "RAM GB"}

// metricPtrs aligns the toggles with metricLabels (fixed order).
func (c *Config) metricPtrs() [10]*bool {
	return [10]*bool{&c.Metrics.Name, &c.Metrics.FPS, &c.Metrics.API, &c.Metrics.CPUPct, &c.Metrics.GPUPct,
		&c.Metrics.GPUTemp, &c.Metrics.VRAMPct, &c.Metrics.VRAMGB, &c.Metrics.RAMPct, &c.Metrics.RAMGB}
}

var fontSizes = []string{"xs", "sm", "md", "lg"}
var fontPx = map[string]int{"xs": 13, "sm": 15, "md": 18, "lg": 24}

var margins = []string{"none", "xs", "sm", "md", "lg"}
var marginPx = map[string]int{"none": 0, "xs": 4, "sm": 8, "md": 12, "lg": 24}

var spacings = []string{"xl", "lg", "md", "sm", "xs", "none"} // menu order
var spacingPx = map[string]int{"none": 0, "xs": 2, "sm": 5, "md": 8, "lg": 12, "xl": 20}

// orientation: value in config.json + name in the menu.
type orientation struct {
	val, name string
}

var orientations = []orientation{{"vertical", "Vertical"}, {"horizontal", "Horizontal"}}

// orientationOf returns the orientation with that val (the first one if it
// doesn't exist; LoadConfig validates beforehand).
func orientationOf(val string) orientation {
	for _, o := range orientations {
		if o.val == val {
			return o
		}
	}

	return orientations[0]
}

var bgPcts = func() (out []int) {
	for p := range 21 { // 0, 5, 10 … 100 (steps of 5)
		out = append(out, p*5)
	}

	return
}()

// bgLabels: menu labels for bgPcts.
var bgLabels = func() (out []string) {
	for _, p := range bgPcts {
		out = append(out, fmt.Sprintf("%d%%", p))
	}

	return out
}()

// snapBg rounds bg to the nearest multiple of 5 (the dialog steps by 5) and
// keeps it 0-100; a hand-edited 33 becomes 35.
func snapBg(bg int) int {
	bg = (bg + 2) / 5 * 5
	return min(max(bg, 0), 100)
}

// offset: per-edge px offset, 0 = none, 0-9999 (clamped in normalize).
// Unmarshals the current numeric format and the old string one ("none", "16").
type offset int

func (o *offset) UnmarshalJSON(b []byte) error {
	var n int

	if json.Unmarshal(b, &n) == nil {
		*o = offset(n)
		return nil
	}

	var s string

	if json.Unmarshal(b, &s) == nil && s != "none" {
		if n, err := strconv.Atoi(s); err == nil {
			*o = offset(n)
			return nil
		}
	}

	*o = 0 // "none", empty or garbage
	return nil
}

// clampOffset keeps a hand-edited offset inside 0-9999.
func clampOffset(o offset) offset {
	return offset(min(max(int(o), 0), 9999))
}

// Text grayscale; Grey/Grey-dark 1 are Steam's (9e9e9e/8a8a8a).
// "Dynamic" has no entry in colorGray: sampleGray picks its gray per
// background; textGray() is its base/fallback (White-grey 2).
var colorOpts = []string{"Dynamic", "White", "White-grey 1", "White-grey 2", "White-grey 3", "Grey", "Grey-dark 1", "Grey-dark 2", "Grey-black", "Black"}
var colorGray = map[string]int{"White": 255, "White-grey 1": 224, "White-grey 2": 198, "White-grey 3": 171, "Grey": 158, "Grey-dark 1": 138, "Grey-dark 2": 110, "Grey-black": 74, "Black": 0}

// outlineOpts: menu order of the contrast ring; outlinePx its radius,
// same scale as margin/spacing (none/xs… stays for the 0 case only).
var outlineOpts = []string{"none", "sm", "md", "lg"}
var outlinePx = map[string]int{"none": 0, "sm": 1, "md": 2, "lg": 3}

// textGray: base gray for normal text. Dynamic has no fixed gray —
// White-grey 2 is its base (sampleGray refines it per background, and it is
// the fallback when the screen can't be captured).
func (c *Config) textGray() int {
	if c.TextColor == "Dynamic" {
		return colorGray["White-grey 2"]
	}

	return colorGray[c.TextColor]
}

var defaultCfg = Config{Corner: 0, Margin: "none", Opacity: 180, FontSize: "sm", Orientation: "horizontal",
	RefreshMs: 500, Hotkey: "CTRL+SHIFT+O", BgOpacity: 0, InnerMargin: "none", Spacing: "xs", TextColor: "Dynamic", Outline: "none", TempWarn: tempWarnDefault,
	HideWhenIdle: true, HideBelowFPS: hideFPSDefault,
	Metrics: Metrics{Name: false, FPS: true, CPUPct: true, GPUPct: true, GPUTemp: true, VRAMPct: true, VRAMGB: false, RAMPct: true, RAMGB: false}}

func configPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "config.json"
	}

	return filepath.Join(filepath.Dir(exe), "config.json")
}

func LoadConfig() Config {
	cfg := defaultCfg
	b, err := os.ReadFile(configPath())
	if err == nil {
		_ = json.Unmarshal(b, &cfg)
	}

	cfg.normalize()

	return cfg
}

// normalize validates/fixes hand-edited fields (pure, so tests can hit it).
func (c *Config) normalize() {
	if c.RefreshMs < 100 {
		c.RefreshMs = defaultCfg.RefreshMs
	}

	// out-of-range corner would panic in the settings dialog (cornerNames[Corner])
	if c.Corner < 0 || c.Corner > 3 {
		c.Corner = defaultCfg.Corner
	}

	c.BgOpacity = snapBg(c.BgOpacity)
	if orientationOf(c.Orientation).val != c.Orientation {
		c.Orientation = defaultCfg.Orientation
	}

	fixStr(&c.FontSize, fontPx, defaultCfg.FontSize)
	fixStr(&c.Outline, outlinePx, defaultCfg.Outline)
	fixStr(&c.Margin, marginPx, defaultCfg.Margin)
	fixStr(&c.InnerMargin, marginPx, defaultCfg.InnerMargin)
	fixStr(&c.Spacing, spacingPx, defaultCfg.Spacing)

	if !slices.Contains(colorOpts, c.TextColor) {
		c.TextColor = defaultCfg.TextColor
	}

	if c.TextColor == "Dynamic" {
		c.BgOpacity = 0 // sampleGray needs the real background visible
	}

	for _, f := range []*offset{&c.OffLeft, &c.OffRight, &c.OffTop, &c.OffBottom} {
		*f = clampOffset(*f)
	}

	if c.Monitor < 0 {
		c.Monitor = 0
	}

	c.TempWarn = clampTemp(c.TempWarn)
	c.HideBelowFPS = clampHideFPS(c.HideBelowFPS)
	c.HideExclusions = parseExclusions(strings.Join(c.HideExclusions, ";"))
}

// fixStr returns the default value if the loaded one is not in the valid table.
func fixStr(dst *string, valid map[string]int, def string) {
	if _, ok := valid[*dst]; !ok {
		*dst = def
	}
}

// parseExclusions: "Code; steam.exe" → ["Code", "steam"] — trimmed, empty
// dropped, ".exe" stripped (any case), deduped case-insensitively.
func parseExclusions(s string) []string {
	var out []string

	for p := range strings.SplitSeq(s, ";") {
		p = strings.TrimSpace(p)
		if len(p) > 4 && strings.EqualFold(p[len(p)-4:], ".exe") {
			p = p[:len(p)-4]
		}

		if p == "" {
			continue
		}

		if !slices.ContainsFunc(out, func(x string) bool { return strings.EqualFold(x, p) }) {
			out = append(out, p)
		}
	}

	return out
}

// clampTemp keeps a hand-edited warning inside 30-120 °C.
func clampTemp(n int) int {
	return min(max(n, tempMin), tempMax)
}

// clampHideFPS keeps a hand-edited auto-hide threshold inside 1-400 FPS.
func clampHideFPS(n int) int {
	return min(max(n, hideFPSMin), hideFPSMax)
}

// excludes: is proc (exe name without .exe) in the hide-when-idle exclusion
// list? The overlay never shows while one of those is focused.
func (c *Config) excludes(proc string) bool {
	return slices.ContainsFunc(c.HideExclusions, func(x string) bool { return strings.EqualFold(x, proc) })
}

// mergeExclusions: the Settings list's selected names, plus previous
// exclusions for apps not offered anymore (closed while excluded, they
// survive until re-offered), deduped case-insensitively.
func mergeExclusions(selected, prev, offered []string) []string {
	var out []string

	seen := map[string]bool{}
	add := func(n string) {
		ln := strings.ToLower(n)
		if !seen[ln] {
			seen[ln] = true
			out = append(out, n)
		}
	}
	for _, n := range selected {
		add(n)
	}

	for _, n := range prev {
		off := false
		for _, o := range offered {
			if strings.EqualFold(o, n) {
				off = true
				break
			}
		}

		if !off {
			add(n)
		}
	}

	return out
}

func SaveConfig(cfg Config) {
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err == nil {
		_ = os.WriteFile(configPath(), b, 0o644)
	}
}
