package main

import (
	"testing"
	"unsafe"
)

// applyAlpha: black background with bgA, white text with textA (premultiplied).
// Every background pixel touches text, so all become outline (gray 255 →
// black outline).
func TestApplyAlpha(t *testing.T) {
	px := []byte{
		0, 0, 0, 0, // background → outline (neighbor is text)
		255, 255, 255, 0, // text
		128, 128, 128, 0, // 50% antialias
	}
	applyAlpha(px, 3, 1, 200, 64, 255, 1, nil)
	// outline: coverage 255 from the text neighbor, black tint
	wantOutA := byte(255*200/255 + 64*(255-255*200/255)/255)
	if px[3] != wantOutA {
		t.Fatalf("outline alpha = %d, want %d", px[3], wantOutA)
	}
	if px[2] != 0 || px[1] != 0 || px[0] != 0 {
		t.Fatalf("outline color = %v, want 0,0,0", px[0:3])
	}
	// text: premult color = 255*200/255 = 200; alpha = composite over the background
	wantTextA := byte(255*200/255 + 64*(255-255*200/255)/255)
	if px[7] != wantTextA {
		t.Fatalf("text alpha = %d, want %d", px[7], wantTextA)
	}
	if px[6] != 200 || px[5] != 200 || px[4] != 200 {
		t.Fatalf("text color = %v, want 200,200,200", px[4:7])
	}
	// aa 50%: a1 = 128*200/255 = 100; alpha = 100 + 64*155/255 = 138
	wantA := byte(128*200/255 + 64*(255-128*200/255)/255)
	if px[11] != wantA {
		t.Fatalf("aa alpha = %d, want %d", px[11], wantA)
	}
	if px[10] != 100 { // 128*200/255 = 100
		t.Fatalf("aa color = %d, want 100", px[10])
	}
}

// applyAlpha with reduced brightness: color scales, alpha doesn't. Dark text
// gets no outline.
func TestApplyAlphaGray(t *testing.T) {
	px := []byte{255, 255, 255, 0, 0, 0, 0, 0} // text, background
	applyAlpha(px, 2, 1, 255, 0, 100, 1, nil)  // gray 100 (~39% white)
	if px[1] != byte(255*100/255) {
		t.Fatalf("text color = %d, want %d", px[1], 255*100/255)
	}
	if px[3] != 255 {
		t.Fatalf("text alpha = %d, want 255 (gray doesn't touch alpha)", px[3])
	}
	// background next to dark text stays plain: no ring
	if px[4] != 0 || px[5] != 0 || px[6] != 0 || px[7] != 0 {
		t.Fatalf("outline pixel = %v, want plain background", px[4:8])
	}
}

// applyAlpha inside an alert span: the span is tinted alert red, the rest
// keeps the theme gray.
func TestApplyAlphaAlert(t *testing.T) {
	px := []byte{255, 255, 255, 0, 255, 255, 255, 0} // two text pixels
	applyAlpha(px, 2, 1, 255, 0, 198, 1, []alertSpan{{x0: 0, x1: 1, y0: 0, y1: 1}})
	_, gr, gb := alertRed(198)
	// BGRA buffer: px[2] is R (the 255), px[0]/px[1] are B/G (the x).
	if px[2] != 255 || px[1] != uint8(gr) || px[0] != uint8(gb) {
		t.Errorf("alert pixel = %v, want %d,%d,%d", px[0:3], gb, gr, 255)
	}
	if px[3] != 255 {
		t.Errorf("alert alpha = %d, want 255", px[3])
	}
	if px[5] != 198 { // outside the span: theme gray
		t.Errorf("normal pixel = %d, want 198", px[5])
	}
}

// outline: 1px dilation around the text, black tint for light text, no ring
// at all for dark text; pixels far from text stay plain background; the ring
// inside an alert span keeps black (not red). Thickness 2 reaches one pixel
// further, thickness 0 disables.
func TestApplyAlphaOutline(t *testing.T) {
	// 5x1: far bg, outline, text, outline, far bg
	px := []byte{
		0, 0, 0, 0,
		0, 0, 0, 0,
		255, 255, 255, 0,
		0, 0, 0, 0,
		0, 0, 0, 0,
	}
	applyAlpha(px, 5, 1, 255, 0, 255, 1, nil) // white text → black outline
	if px[3] != 0 || px[19] != 0 {
		t.Errorf("far bg not outlined: alphas %d/%d, want 0", px[3], px[19])
	}
	if px[7] != 255 || px[15] != 255 {
		t.Errorf("outline alphas = %d/%d, want 255", px[7], px[15])
	}
	if px[4] != 0 || px[5] != 0 || px[6] != 0 {
		t.Errorf("outline color = %v, want 0,0,0 (black for white text)", px[4:7])
	}
	applyAlpha(px, 5, 1, 255, 0, 74, 1, nil) // dark text → no outline
	if px[4] != 0 || px[5] != 0 || px[6] != 0 || px[7] != 0 {
		t.Errorf("dark text outlined anyway: pixel = %v, want plain background", px[4:8])
	}

	// thickness 2: the far bg pixels are now 2px from text → ring reaches them
	px2 := []byte{
		0, 0, 0, 0,
		0, 0, 0, 0,
		255, 255, 255, 0,
		0, 0, 0, 0,
		0, 0, 0, 0,
	}
	applyAlpha(px2, 5, 1, 255, 0, 255, 2, nil)
	if px2[3] != 255 || px2[19] != 255 {
		t.Errorf("thick ring doesn't reach 2px: alphas %d/%d, want 255", px2[3], px2[19])
	}

	// thickness 0: neighbors stay plain background
	px0 := []byte{
		0, 0, 0, 0,
		255, 255, 255, 0,
		0, 0, 0, 0,
	}
	applyAlpha(px0, 3, 1, 255, 0, 255, 0, nil)
	if px0[3] != 0 || px0[11] != 0 {
		t.Errorf("outline=0 outlines anyway: alphas %d/%d, want 0", px0[3], px0[11])
	}

	// ring next to alert text: contrast tint, not the span's red
	px = []byte{
		0, 0, 0, 0, 0, 0, 0, 0,
		255, 255, 255, 0, 255, 255, 255, 0,
	}
	applyAlpha(px, 4, 1, 255, 0, 198, 1, []alertSpan{{x0: 0, x1: 4, y0: 0, y1: 1}})
	_, gr, _ := alertRed(198)
	if px[0] != 0 || px[1] != 0 || px[2] != 0 {
		t.Errorf("outline in span = %v, want black ring (not red %d)", px[0:3], gr)
	}
}

// alertRed: pure red at the dark end, saturation clamp at the light end,
// Rec.709 luminance matched to the gray in the middle zone, monotonic.
func TestAlertRed(t *testing.T) {
	if r, g, b := alertRed(0); r != 255 || g != 0 || b != 0 {
		t.Errorf("alertRed(0) = %d,%d,%d, want 255,0,0", r, g, b)
	}
	if _, g, _ := alertRed(255); g > 150 {
		t.Errorf("alertRed(255): g = %d, want <= 150 (no fading to pink)", g)
	}
	_, g, _ := alertRed(0x9e) // Grey
	L := 0.2126*255 + 0.7874*float64(g)
	if L < 157 || L > 159 {
		t.Errorf("alertRed(Grey) luminance = %.1f, want ~158", L)
	}
	_, g1, _ := alertRed(100)
	_, g2, _ := alertRed(140)
	if g1 >= g2 {
		t.Errorf("alertRed not monotonic: %d >= %d", g1, g2)
	}
}

// alertOf: alert flag of the last seg (the value) of the line with that title.
func alertOf(t *testing.T, lines [][]seg, title string) bool {
	t.Helper()
	for _, l := range lines {
		if len(l) > 0 && l[0].s == title {
			return l[len(l)-1].alert
		}
	}
	t.Fatalf("line %q not found", title)
	return false
}

// Alert threshold per metric: CPU/GPU >=99, RAM/VRAM >=95% of the total; n/a
// and values just below the threshold don't alert. Alerts fire with every
// text color (alertRed tints the red for contrast with each gray).
func TestLinesAlert(t *testing.T) {
	cfg := defaultCfg
	cfg.Orientation = "vertical" // one line per metric
	mk := func(f func(*Snapshot)) Snapshot {
		s := Snapshot{CPU: 50, GPU: 50, GPUTemp: -1,
			RAMLoad: 50, RAMUsed: 8, RAMTotal: 16,
			VRAMUsed: 4, VRAMTotal: 8}
		f(&s)
		return s
	}
	for _, c := range []struct {
		name string
		snap Snapshot
		line string
		want bool
	}{
		{"CPU 98.9", mk(func(s *Snapshot) { s.CPU = 98.9 }), "CPU", false},
		{"CPU 99", mk(func(s *Snapshot) { s.CPU = 99 }), "CPU", true},
		{"GPU n/a", mk(func(s *Snapshot) { s.GPU = -1 }), "GPU", false},
		{"GPU 99", mk(func(s *Snapshot) { s.GPU = 99 }), "GPU", true},
		{"VRAM 7.5/8", mk(func(s *Snapshot) { s.VRAMUsed = 7.5 }), "VRAM", false},
		{"VRAM 7.6/8", mk(func(s *Snapshot) { s.VRAMUsed = 7.6 }), "VRAM", true},
		{"VRAM no total", mk(func(s *Snapshot) { s.VRAMUsed = 4; s.VRAMTotal = 0 }), "VRAM", false},
		{"RAM 94", mk(func(s *Snapshot) { s.RAMLoad = 94 }), "RAM", false},
		{"RAM 95", mk(func(s *Snapshot) { s.RAMLoad = 95 }), "RAM", true},
	} {
		ov := &overlay{cfg: cfg, snap: c.snap}
		if got := alertOf(t, ov.lines(), c.line); got != c.want {
			t.Errorf("%s: alert = %v, want %v", c.name, got, c.want)
		}
	}
}

// Structs must replicate the exact x64 C layout; a wrong pad shifts fields
// and the Win32 APIs read garbage (see the tray icon bug).
func TestStructLayoutC(t *testing.T) {
	for _, c := range []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"notifyIconDataW", unsafe.Sizeof(notifyIconDataW{}), 976},
		{"monitorInfo", unsafe.Sizeof(monitorInfo{}), 40},
		{"msg", unsafe.Sizeof(msg{}), 48},
		{"wndClassExW", unsafe.Sizeof(wndClassExW{}), 80},
		{"paintStruct", unsafe.Sizeof(paintStruct{}), 72},
		{"pdhFmtCounterValueItemW", unsafe.Sizeof(pdhFmtCounterValueItemW{}), 24},
	} {
		if c.got != c.want {
			t.Errorf("%s: size %d, want %d (broken C layout)", c.name, c.got, c.want)
		}
	}
	// critical NOTIFYICONDATAW offsets
	var nid notifyIconDataW
	if o := unsafe.Offsetof(nid.UFlags); o != 20 {
		t.Errorf("UFlags at offset %d, want 20", o)
	}
	if o := unsafe.Offsetof(nid.UCallbackMessage); o != 24 {
		t.Errorf("UCallbackMessage at offset %d, want 24", o)
	}
	if o := unsafe.Offsetof(nid.HIcon); o != 32 {
		t.Errorf("HIcon at offset %d, want 32", o)
	}
	// DXGI_ADAPTER_DESC1 is no longer parsed with a fixed struct: there are
	// two layouts in the wild (with/without Flags) and parseAdapterDesc picks
	// by validation.
}

func TestParseAdapterDesc(t *testing.T) {
	mk := func(flagsFirst bool) [320]byte {
		var b [320]byte
		ids := []uint32{0x10de, 0x2206, 0x87b01043, 0xa1} // NVIDIA 3080
		off := 256
		if flagsFirst {
			off = 260
		}
		for i, v := range ids {
			*(*uint32)(unsafe.Pointer(&b[off+4*i])) = v
		}
		vOff, lOff := 272, 296
		if flagsFirst {
			vOff, lOff = 280, 304
		}
		*(*uint64)(unsafe.Pointer(&b[vOff])) = 10 << 30
		*(*uint32)(unsafe.Pointer(&b[lOff])) = 0x139db
		*(*uint32)(unsafe.Pointer(&b[lOff+4])) = 0
		return b
	}
	for _, first := range []bool{true, false} {
		b := mk(first)
		d, ok := parseAdapterDesc(b[:])
		if !ok || d.dedicated != 10<<30 || d.luidLow != 0x139db || d.luidHigh != 0 {
			t.Errorf("flagsFirst=%v: got %+v ok=%v, want 10GiB luid 139db-0", first, d, ok)
		}
	}
}

func TestColorGray(t *testing.T) {
	// Grey/Grey-dark 1 replicate Steam's greys (9e9e9e/8a8a8a).
	if colorGray["Grey"] != 0x9e || colorGray["Grey-dark 1"] != 0x8a {
		t.Fatalf("Steam greys wrong: %d/%d", colorGray["Grey"], colorGray["Grey-dark 1"])
	}
	// Dynamic has no fixed gray (sampleGray picks it); the rest map 1:1.
	if len(colorOpts) != len(colorGray)+1 || colorOpts[0] != "Dynamic" || len(colorOpts) > 10 {
		t.Fatalf("inconsistent palette: %d/%d (+Dynamic)", len(colorOpts), len(colorGray))
	}
	// The 111..137 gap separates ring (>=124 renders it) from no-ring; a
	// color inside it would make the settings combo (enabled) disagree with
	// the render (silently skipped).
	for name, g := range colorGray {
		if g >= 111 && g <= 137 {
			t.Errorf("%s gray %d inside the 111..137 ring gap", name, g)
		}
	}
}

func TestHUDAnchors(t *testing.T) {
	screen := rect{Left: -1440, Top: -900}
	work := rect{Left: -1416, Top: -876, Bottom: -40}
	for i, want := range [...]struct{ x, y int64 }{
		{-1412, -872}, {-244, -872}, {-1412, -124}, {-244, -124},
		{-840, -872}, {-1412, -490}, {-840, -490}, {-244, -490}, {-840, -124},
	} {
		cfg := Config{Corner: i, Margin: "xs"}
		x, y, outside := hudPosition(work, screen, 240, 80, cfg)
		if x != want.x || y != want.y || outside {
			t.Errorf("%s = (%d, %d), outside %v; want (%d, %d) inside", hudPositions[i].name, x, y, outside, want.x, want.y)
		}
	}
}

func TestHUDBounds(t *testing.T) {
	screen := rect{Left: -1440, Top: -900}
	work := rect{Left: -1416, Top: -876, Bottom: -40}
	for _, tt := range []struct {
		name    string
		cfg     Config
		width   int32
		x, y    int64
		outside bool
	}{
		{"flush with top and left edges", Config{OffRight: 25, OffLeft: 1, OffBottom: 27, OffTop: 3}, 240, -1440, -900, false},
		{"one pixel beyond left edge", Config{OffRight: 25}, 240, -1441, -876, true},
		{"fully outside", Config{OffRight: 12000}, 240, -13416, -876, true},
		{"fits within taskbar area", Config{Corner: 3, OffTop: 40}, 240, -240, -80, false},
		{"one pixel beyond bottom edge", Config{Corner: 3, OffTop: 41}, 240, -240, -79, true},
		{"wider than display", Config{Corner: 6}, 1600, -1520, -490, true},
		{"extreme negative coordinate", Config{OffRight: maxOffset}, 240, -2147485063, -876, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			x, y, outside := hudPosition(work, screen, tt.width, 80, tt.cfg)
			if x != tt.x || y != tt.y || outside != tt.outside {
				t.Errorf("got (%d, %d), outside %v; want (%d, %d), outside %v", x, y, outside, tt.x, tt.y, tt.outside)
			}
		})
	}
}
