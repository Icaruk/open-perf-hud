package main

import (
	"encoding/json"
	"slices"
	"testing"
)

// offset migration: numbers in, old string format ("none"/"16") and garbage
// still accepted.
func TestOffsetUnmarshal(t *testing.T) {
	for _, c := range []struct {
		json string
		want offset
	}{
		{`36`, 36},
		{`0`, 0},
		{`"36"`, 36},
		{`"none"`, 0},
		{`""`, 0},
		{`"abc"`, 0},
	} {
		var o offset

		if err := json.Unmarshal([]byte(c.json), &o); err != nil || o != c.want {
			t.Errorf("Unmarshal(%s) = %d, %v; want %d", c.json, o, err, c.want)
		}
	}

	// full Config wiring; clamping to 9999 is normalize's job, not the unmarshal's
	var cfg Config

	err := json.Unmarshal([]byte(`{"offsetLeft":"36","offsetRight":"none","offsetTop":7,"offsetBottom":"12000"}`), &cfg)
	if err != nil || cfg.OffLeft != 36 || cfg.OffRight != 0 || cfg.OffTop != 7 || cfg.OffBottom != 12000 {
		t.Fatalf("Config offsets = %d %d %d %d (%v)", cfg.OffLeft, cfg.OffRight, cfg.OffTop, cfg.OffBottom, err)
	}

	// and back out: saving writes numbers
	out, err := json.Marshal(cfg.OffLeft)
	if err != nil || string(out) != "36" {
		t.Fatalf("Marshal(offset) = %s (%v), want 36", out, err)
	}
}

func TestSnapBg(t *testing.T) {
	for _, c := range []struct{ in, want int }{
		{0, 0}, {2, 0}, {3, 5}, {33, 35}, {37, 35}, {38, 40},
		{50, 50}, {99, 100}, {100, 100}, {103, 100}, {-9, 0},
	} {
		if got := snapBg(c.in); got != c.want {
			t.Errorf("snapBg(%d) = %d, want %d", c.in, got, c.want)
		}
	}
}

// normalize: hand-edited configs come back inside the valid ranges, and
// Dynamic forces the background off (sampleGray needs the real background).
func TestNormalize(t *testing.T) {
	cfg := defaultCfg
	cfg.TextColor = "White-grey 2" // a fixed gray: the snap below must survive
	cfg.BgOpacity = 33
	cfg.OffLeft = -5
	cfg.OffBottom = 12000
	cfg.normalize()

	if cfg.BgOpacity != 35 {
		t.Errorf("bgOpacity = %d, want 35", cfg.BgOpacity)
	}

	if cfg.OffLeft != 0 || cfg.OffBottom != 9999 {
		t.Errorf("offsets = %d/%d, want 0/9999", cfg.OffLeft, cfg.OffBottom)
	}

	cfg = defaultCfg
	cfg.TextColor = "Dynamic"
	cfg.BgOpacity = 40
	cfg.normalize()

	if cfg.BgOpacity != 0 {
		t.Errorf("Dynamic bgOpacity = %d, want 0", cfg.BgOpacity)
	}

	// Monitor is clamped at 0 (Focused); exclusions are cleaned up and deduped.
	cfg = defaultCfg
	cfg.Monitor = -3
	cfg.HideExclusions = []string{" Code.exe ", "code", ""}
	cfg.normalize()

	if cfg.Monitor != 0 {
		t.Errorf("monitor = %d, want 0", cfg.Monitor)
	}

	if !slices.Equal(cfg.HideExclusions, []string{"Code"}) {
		t.Errorf("hideExclusions = %q, want [Code]", cfg.HideExclusions)
	}

	// the temperature warning stays inside 30-120 °C
	for _, c := range []struct{ in, want int }{{0, 30}, {29, 30}, {95, 95}, {121, 120}} {
		if got := clampTemp(c.in); got != c.want {
			t.Errorf("clampTemp(%d) = %d, want %d", c.in, got, c.want)
		}
	}

	if defaultCfg.TempWarn != 85 {
		t.Errorf("default tempWarn = %d, want 85", defaultCfg.TempWarn)
	}

	// the auto-hide threshold stays inside 1-400 FPS
	for _, c := range []struct{ in, want int }{{0, 1}, {-3, 1}, {15, 15}, {401, 400}} {
		if got := clampHideFPS(c.in); got != c.want {
			t.Errorf("clampHideFPS(%d) = %d, want %d", c.in, got, c.want)
		}
	}

	if defaultCfg.HideBelowFPS != 15 {
		t.Errorf("default hideBelowFps = %d, want 15", defaultCfg.HideBelowFPS)
	}
}

// parseExclusions: "; "-separated names, trimmed, ".exe" stripped (any case),
// deduped case-insensitively.
func TestParseExclusions(t *testing.T) {
	if got := parseExclusions(" Code.exe ; steam; ; CODE "); !slices.Equal(got, []string{"Code", "steam"}) {
		t.Errorf("parseExclusions = %q, want [Code steam]", got)
	}

	if got := parseExclusions("  ; "); got != nil {
		t.Errorf("parseExclusions(spaces) = %q, want nil", got)
	}
}

// excludes: case-insensitive membership, like the process names it matches.
func TestExcludes(t *testing.T) {
	cfg := defaultCfg
	cfg.HideExclusions = []string{"Code", "steam"}
	for _, c := range []struct {
		proc string
		want bool
	}{
		{"Code", true},
		{"code", true},
		{"Steam", true},
		{"vscode", false},
	} {
		if got := cfg.excludes(c.proc); got != c.want {
			t.Errorf("excludes(%q) = %v, want %v", c.proc, got, c.want)
		}
	}
}

func TestTextGray(t *testing.T) {
	cfg := defaultCfg // Dynamic: base/fallback gray
	if g := cfg.textGray(); g != 198 {
		t.Errorf("textGray(default) = %d, want 198", g)
	}

	cfg.TextColor = "Dynamic"
	if g := cfg.textGray(); g != 198 { // base/fallback gray of Dynamic
		t.Errorf("textGray(Dynamic) = %d, want 198", g)
	}

	cfg.TextColor = "White"
	if g := cfg.textGray(); g != 255 {
		t.Errorf("textGray(White) = %d, want 255", g)
	}
}
