package main

// Native settings dialog: programmatic Win32 controls, zero dependencies.
// One window at a time on the overlay's thread — the overlay's WM_TIMER
// keeps firing while it is open, so every change previews live.

import (
	"fmt"
	"slices"
	"strconv"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ---- Win32 constants for the dialog ----

const (
	wsOverlappedWindow = wsCaption | wsSysMenu | wsMinimizeBox
	wsCaption          = 0x00C00000
	wsSysMenu          = 0x00080000
	wsMinimizeBox      = 0x00020000
	wsChild            = 0x40000000
	wsVisible          = 0x10000000
	wsTabStop          = 0x00010000
	wsBorder           = 0x00800000
	wsVScroll          = 0x00200000

	wmCommand        = 0x0111
	wmNotify         = 0x004E
	wmCtlcolorstatic = 0x0138

	cbsDropdownlist = 0x0003
	bsGroupbox      = 0x0007
	bsAutocheckbox  = 0x0003
	bsPushbutton    = 0x0000
	esNumber        = 0x2000

	wmSetfont    = 0x0030
	cbAddstring  = 0x0143
	cbSetcursel  = 0x014E
	cbGetcursel  = 0x0147
	bmGetcheck   = 0x00F0
	bmSetcheck   = 0x00F1
	bstChecked   = 1
	enKillfocus  = 0x0200
	enChange     = 0x0300
	cbnSelchange = 1
	bnClicked    = 0

	whiteBrush   = 0 // GetStockObject
	colorWindow  = 5 // class background brush = COLOR_WINDOW + 1 (white)
	idcArrow     = 32512
	cwUseDefault = 0x80000000
	swShow       = 5

	idCombo = 100 // + index in comboDefs
	idOff   = 200 // + 0..3 (offLabels)
	idCheck = 300 // + index in metricLabels
	idClose = 400

	idHide = 500 // auto-hide checkbox
	idList = 501 // exclusion check-list (flat tree view)
	idTemp = 502 // temperature warning edit
	idFps  = 503 // auto-hide FPS threshold edit
	idStrt = 504 // run at startup checkbox

	// Exclusion list: a SysTreeView32 with TVS_CHECKBOXES — Windows' own
	// check list, themed boxes included, nothing drawn by us.
	tvsShowselAlways   = 0x0020
	tvsCheckboxes      = 0x0100
	tvsFullRowSelect   = 0x1000
	iccTreeview        = 0x0002
	tvFirst            = 0x1100
	tvmSetIndent       = tvFirst + 7
	tvmGetNextItem     = tvFirst + 10
	tvmInsertItemW     = tvFirst + 50
	tvmGetItemW        = tvFirst + 62
	tvmSetItemW        = tvFirst + 63
	tvgnRoot           = 0
	tvgnNext           = 1
	tvnSelChangingA    = -401
	tvnSelChangingW    = -450
	tvifText           = 0x0001
	tvifState          = 0x0008
	tvifHandle         = 0x0010
	tvisStateImageMask = 0xF000
	tvStateChecked     = 0x2000 // INDEXTOSTATEIMAGEMASK(2): 1 = empty box, 2 = checked
	tviLast            = ^uintptr(1)
	gwlStyle           = ^uintptr(15)

	idxMonitor   = 1 // comboDefs indexes
	idxTextSize  = 2
	idxTextColor = 3
	idxOutline   = 4
	idxBg        = 5

	maxOff = 9999
)

var (
	procSendMessageW     = moduser32.NewProc("SendMessageW")
	procEnableWindow     = moduser32.NewProc("EnableWindow")
	procGetWindowTextW   = moduser32.NewProc("GetWindowTextW")
	procSetWindowTextW   = moduser32.NewProc("SetWindowTextW")
	procAdjustWindowRect = moduser32.NewProc("AdjustWindowRect")
	procLoadCursorW      = moduser32.NewProc("LoadCursorW")
	procGetStockObject   = modgee32.NewProc("GetStockObject")
	procSetWindowLongW   = moduser32.NewProc("SetWindowLongW")

	modcomctl32         = windows.NewLazySystemDLL("comctl32.dll")
	procInitCommonCtrls = modcomctl32.NewProc("InitCommonControlsEx")
)

// comboDef: one COMBOBOX row — options, current index and setter. Successor
// of the old tray menuOpts, now against *Config.
type comboDef struct {
	label string
	opts  []string
	cur   func(*Config) int
	set   func(*overlay, int)
}

// curStr: current index of the config's value among opts.
func curStr(opts []string, get func(*Config) string) func(*Config) int {
	return func(c *Config) int { return slices.Index(opts, get(c)) }
}

var orientationNames = []string{orientations[0].name, orientations[1].name}

// monitorOpts: labels for the Monitor combo — Focused, then one entry per
// attached monitor with its number, resolution and primary mark (Windows'
// enumeration numbers don't always match the ones in its own Settings app).
func monitorOpts() []string {
	out := []string{"Focused"}
	for i, m := range monitors() {
		s := fmt.Sprintf("%d · %dx%d", i+1,
			m.RcMonitor.Right-m.RcMonitor.Left, m.RcMonitor.Bottom-m.RcMonitor.Top)
		if m.DwFlags&1 != 0 { // MONITORINFOF_PRIMARY
			s += " (primary)"
		}

		out = append(out, s)
	}

	return out
}

// monitorCur: index of the current monitor option; a monitor that no longer
// exists shows as Focused (the position fallback behaves the same).
func monitorCur(c *Config) int {
	if c.Monitor > len(monitors()) { // no comboDefs ref: init cycle
		return 0
	}

	return c.Monitor
}

var comboDefs = []comboDef{
	{"Position", cornerNames[:], func(c *Config) int { return c.Corner },
		func(o *overlay, i int) { o.cfg.Corner = i }},
	{"Monitor", nil, monitorCur, // opts built per dialog open (monitorOpts)
		func(o *overlay, i int) { o.cfg.Monitor = i }},
	{"Text size", fontSizes, curStr(fontSizes, func(c *Config) string { return c.FontSize }),
		func(o *overlay, i int) { o.cfg.FontSize = fontSizes[i]; o.makeFont() }},
	{"Text color", colorOpts, curStr(colorOpts, func(c *Config) string { return c.TextColor }),
		func(o *overlay, i int) { o.cfg.TextColor = colorOpts[i] }},
	{"Outline", outlineOpts, curStr(outlineOpts, func(c *Config) string { return c.Outline }),
		func(o *overlay, i int) { o.cfg.Outline = outlineOpts[i] }},
	{"Background", bgLabels, func(c *Config) int { return c.BgOpacity / 5 },
		func(o *overlay, i int) { o.cfg.BgOpacity = bgPcts[i] }},
	{"Layout", orientationNames, curStr(orientationNames, func(c *Config) string { return orientationOf(c.Orientation).name }),
		func(o *overlay, i int) { o.cfg.Orientation = orientations[i].val }},
	{"Margin", margins, curStr(margins, func(c *Config) string { return c.Margin }),
		func(o *overlay, i int) { o.cfg.Margin = margins[i] }},
	{"Inner margin", margins, curStr(margins, func(c *Config) string { return c.InnerMargin }),
		func(o *overlay, i int) { o.cfg.InnerMargin = margins[i] }},
	{"Item spacing", spacings, curStr(spacings, func(c *Config) string { return c.Spacing }),
		func(o *overlay, i int) { o.cfg.Spacing = spacings[i] }},
}

var offLabels = [4]string{"Left", "Right", "Top", "Bottom"}

func offPtrs(c *Config) [4]*offset {
	return [4]*offset{&c.OffLeft, &c.OffRight, &c.OffTop, &c.OffBottom}
}

type settingsDlg struct {
	ov     *overlay
	hwnd   uintptr
	font   uintptr
	combos []uintptr // len(comboDefs)
	edits  []uintptr // len(offLabels)
	checks []uintptr // len(metricLabels)

	hideChk  uintptr    // auto-hide checkbox
	hideEd   uintptr    // auto-hide FPS threshold edit
	exclList uintptr    // open apps, check-list; checked = excluded
	addApps  []appEntry // what the list offers (label → name), in item order
	built    bool       // false while the list is being populated (ignore its notifications)
	tempEd   uintptr    // temperature warning edit
	strtChk  uintptr    // run at startup checkbox
}

// tvItem / tvInsert / nmHdr: TVITEMW / TVINSERTSTRUCTW / NMHDR, exact x64
// C layout — the exclusion check-list (a flat tree view).

type tvItem struct {
	Mask             uint32
	HItem            uintptr
	State, StateMask uint32
	PszText          *uint16
	CchTextMax       int32
	IImage           int32
	ISelImage        int32
	CChildren        int32
	LParam           uintptr
}

type tvInsert struct {
	Parent, After uintptr
	Item          tvItem
}

type nmHdr struct {
	HwndFrom, IDFrom uintptr
	Code             uint32
}

var (
	settingsInst       *settingsDlg // the open dialog, nil when closed
	settingsRegistered bool
)

// openSettings shows the settings window (or foregrounds the existing one).
func openSettings(ov *overlay) {
	if settingsInst != nil {
		procSetForegroundWindow.Call(settingsInst.hwnd)

		return
	}

	className, _ := syscall.UTF16PtrFromString("OpenPerfHudSettings")
	if !settingsRegistered {
		cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
		icon := loadAppIcon() // exe icon (rsrc.syso ID 1), same as the tray
		wc := wndClassExW{
			CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
			LpfnWndProc:   syscall.NewCallback(settingsWndProc),
			HInstance:     hInstance(),
			HCursor:       cursor,
			HIcon:         icon,
			HIconSm:       icon,
			HBrBackground: colorWindow + 1, // white, modern flat look
			LpszClassName: className,
		}
		if r1, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r1 == 0 {
			return
		}

		settingsRegistered = true
	}

	// client 640x745 (bottom = Close's bottom + 4, see buildControls)
	rc := rect{Right: 640, Bottom: 745}
	procAdjustWindowRect.Call(uintptr(unsafe.Pointer(&rc)), wsOverlappedWindow, 0)

	title, _ := syscall.UTF16PtrFromString("Open Perf HUD v" + version + " — Settings")
	hwnd, _, _ := procCreateWindowExW.Call(0,
		uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(title)),
		uintptr(wsOverlappedWindow),
		cwUseDefault, cwUseDefault,
		uintptr(rc.Right-rc.Left), uintptr(rc.Bottom-rc.Top),
		0, 0, hInstance(), 0)
	if hwnd == 0 {
		return
	}

	d := &settingsDlg{ov: ov, hwnd: hwnd,
		combos: make([]uintptr, len(comboDefs)),
		edits:  make([]uintptr, len(offLabels)),
		checks: make([]uintptr, len(metricLabels))}
	d.font = d.makeFont()
	settingsInst = d
	// monitor options are rebuilt on every open: monitors come and go
	comboDefs[idxMonitor].opts = monitorOpts()
	icc := [2]uint32{8, iccTreeview} // INITCOMMONCONTROLSEX: size, classes
	procInitCommonCtrls.Call(uintptr(unsafe.Pointer(&icc[0])))
	d.buildControls()
	procShowWindow.Call(hwnd, swShow)
	procSetForegroundWindow.Call(hwnd)
}

// makeFont: Segoe UI 9pt (negative height = char height, not cell height),
// ClearType — the modern Windows UI font; DEFAULT_GUI_FONT looks dated.
func (d *settingsDlg) makeFont() uintptr {
	face, _ := syscall.UTF16PtrFromString("Segoe UI")
	h := int32(-12) // 9pt, negative = char height (variable: uintptr(-12) would overflow)
	f, _, _ := procCreateFontW.Call(
		uintptr(h), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0,
		uintptr(unsafe.Pointer(face)))
	return f
}

func settingsWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case wmCommand:
		if d := settingsInst; d != nil {
			d.command(wParam)
		}
	case wmNotify:
		if h := (*nmHdr)(uintptrPtr(lParam)); h.IDFrom == idList {
			// a check-list, not a navigator: no row highlight, or it would
			// jump to whichever box was clicked
			if c := int32(h.Code); c == tvnSelChangingA || c == tvnSelChangingW {
				return 1 // TRUE: veto the selection change
			}

			// the control has already toggled the box by the time it
			// notifies; just read the new state
			if settingsInst != nil && settingsInst.built {
				settingsInst.syncExclusions()
			}
		}

	case wmCtlcolorstatic: // labels and group boxes: paint their text on white
		brush, _, _ := procGetStockObject.Call(whiteBrush)
		return brush
	case wmDestroy:
		if d := settingsInst; d != nil {
			d.syncExclusions() // a last toggle whose notification we may have missed
			procDeleteObject.Call(d.font)
		}

		settingsInst = nil // no PostQuitMessage: the overlay keeps running
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

// command applies a WM_COMMAND notification: combo selection, offset edit,
// metric check or Close.
func (d *settingsDlg) command(wParam uintptr) {
	code, id := wParam>>16, wParam&0xffff
	ov := d.ov
	switch {
	case code == cbnSelchange && id >= idCombo && id < idCombo+uintptr(len(comboDefs)):
		i := int(id - idCombo)
		sel, _, _ := procSendMessageW.Call(d.combos[i], cbGetcursel, 0, 0)
		if int(sel) < 0 {
			return
		}

		comboDefs[i].set(ov, int(sel))

		if i == idxTextColor {
			d.syncBg()
			d.syncOutline()
		}

		ov.cfgChanged()
	case code == enChange && id >= idOff && id < idOff+uintptr(len(offLabels)):
		i := int(id - idOff)
		*offPtrs(&ov.cfg)[i] = offset(clampOff(winText(d.edits[i])))
		ov.cfgChanged()
	case code == enKillfocus && id >= idOff && id < idOff+uintptr(len(offLabels)):
		// EN_CHANGE already clamped the value; rewrite the text itself once
		// editing ends.
		if n := atoiOr0(winText(d.edits[id-idOff])); n > maxOff {
			setWinText(d.edits[id-idOff], strconv.Itoa(maxOff))
		}
	case code == bnClicked && id >= idCheck && id < idCheck+uintptr(len(metricLabels)):
		i := int(id - idCheck)
		chk, _, _ := procSendMessageW.Call(d.checks[i], bmGetcheck, 0, 0)
		*ov.cfg.metricPtrs()[i] = chk == bstChecked
		ov.cfgChanged()
	case code == bnClicked && id == idHide:
		chk, _, _ := procSendMessageW.Call(d.hideChk, bmGetcheck, 0, 0)
		ov.cfg.HideWhenIdle = chk == bstChecked
		ov.autoHidden = false // un-hide immediately when re-enabled
		ov.applyVisible()
		procEnableWindow.Call(d.hideEd, chk) // the threshold applies only while checked
		ov.cfgChanged()
	case code == enChange && id == idFps:
		// live value is clamped; the text itself is rewritten once editing ends
		ov.cfg.HideBelowFPS = clampHideFPS(atoiOr0(winText(d.hideEd)))
		ov.cfgChanged()
	case code == enKillfocus && id == idFps:
		setWinText(d.hideEd, strconv.Itoa(ov.cfg.HideBelowFPS))
	case code == enChange && id == idTemp:
		// live value is clamped; the text itself is rewritten once editing ends
		ov.cfg.TempWarn = clampTemp(atoiOr0(winText(d.tempEd)))
		ov.cfgChanged()
	case code == enKillfocus && id == idTemp:
		setWinText(d.tempEd, strconv.Itoa(ov.cfg.TempWarn))
	case code == bnClicked && id == idStrt:
		chk, _, _ := procSendMessageW.Call(d.strtChk, bmGetcheck, 0, 0)
		if err := setStartup(chk == bstChecked); err != nil {
			// the OS entry didn't change: put the box back and say why
			procSendMessageW.Call(d.strtChk, bmSetcheck, chk^1, 0)
			startupErr(err)
		}
	case code == bnClicked && id == idClose:
		procDestroyWindow.Call(d.hwnd)
	}
}

// syncExclusions: the check-list's checked items → HideExclusions; an
// exclusion for an app not offered (closed while excluded) survives until
// re-offered.
func (d *settingsDlg) syncExclusions() {
	var selected, offered []string

	h, _, _ := procSendMessageW.Call(d.exclList, tvmGetNextItem, tvgnRoot, 0)
	for i := 0; h != 0 && i < len(d.addApps); i++ { // items are in addApps order
		offered = append(offered, d.addApps[i].name)
		it := tvItem{Mask: tvifState | tvifHandle, HItem: h, StateMask: tvisStateImageMask}
		r, _, _ := procSendMessageW.Call(d.exclList, tvmGetItemW, 0, uintptr(unsafe.Pointer(&it)))
		if r != 0 && it.State&tvisStateImageMask == tvStateChecked {
			selected = append(selected, d.addApps[i].name)
		}

		h, _, _ = procSendMessageW.Call(d.exclList, tvmGetNextItem, tvgnNext, h)
	}

	d.ov.cfg.HideExclusions = mergeExclusions(selected, d.ov.cfg.HideExclusions, offered)
	d.ov.cfgChanged()
}

// syncBg: with Dynamic the background is forced to 0 (sampleGray needs the
// real background visible), so the combo locks at 0%; with a concrete gray
// it is enabled and shows the current value.
func (d *settingsDlg) syncBg() {
	dyn := d.ov.cfg.TextColor == "Dynamic"
	enable := uintptr(1)
	if dyn {
		enable = 0
		d.ov.cfg.BgOpacity = 0
	}

	procEnableWindow.Call(d.combos[idxBg], enable)

	sel := uintptr(comboDefs[idxBg].cur(&d.ov.cfg))
	if dyn {
		sel = 0
	}

	procSendMessageW.Call(d.combos[idxBg], cbSetcursel, sel, 0)
}

// syncOutline: the dark text colors (Grey-dark 2 and darker) render without
// a ring — it would smother them — so while one is selected the Outline
// combo resets to none and locks.
func (d *settingsDlg) syncOutline() {
	dark := d.ov.cfg.textGray() < 124
	enable := uintptr(1)
	sel := uintptr(comboDefs[idxOutline].cur(&d.ov.cfg))
	if dark {
		enable = 0
		d.ov.cfg.Outline = "none"
		sel = 0
	}

	procEnableWindow.Call(d.combos[idxOutline], enable)
	procSendMessageW.Call(d.combos[idxOutline], cbSetcursel, sel, 0)
}

// buildControls creates the groups and controls. Two columns: where/when
// the overlay shows and its looks on the left, exclusions and spacing on
// the right.
func (d *settingsDlg) buildControls() {
	// Box layout: every box gets the same breathing room above and below
	// its content (Offsets is the model), so no control touches a border
	// and heights follow from the content, never from a hand-picked number.
	const (
		rowH      = int32(36) // combo row pitch
		ctlH      = int32(22) // closed combo / checkbox
		groupPadT = int32(28) // box top → first control
		groupPadB = int32(14) // last control → box bottom
		gap       = int32(8)  // between boxes
	)

	boxH := func(pitch, rows, ctl int32) int32 {
		return groupPadT + (rows-1)*pitch + ctl + groupPadB
	}
	group := func(text string, x, y, w, h int32) {
		d.ctl("BUTTON", text, bsGroupbox, x, y, w, h, 0)
	}
	// edit: a single-line numeric EDIT. Its text is top-aligned, so the
	// control is one line tall and centered on the row, like the combos.
	edit := func(x, y, w, id int32) uintptr {
		return d.ctl("EDIT", "", wsBorder|wsTabStop|esNumber, x, y+3, w, 20, id)
	}

	// Left column: Visibility over Appearance
	visY := int32(8)
	group("Visibility", 8, visY, 300, boxH(rowH, 2, ctlH)) // where and when the overlay shows
	d.comboAt(1, visY+groupPadT, 20, 112, 184)             // Monitor

	// Auto-hide: the checkbox label flows into the threshold edit, one
	// sentence: "Hide when drawing less than [ 15 ] FPS".
	fpsY := visY + groupPadT + rowH
	d.hideChk = d.ctl("BUTTON", "Hide when drawing less than", bsAutocheckbox|wsTabStop, 20, fpsY, 188, ctlH, idHide)
	d.hideEd = edit(212, fpsY, 44, idFps)
	setWinText(d.hideEd, strconv.Itoa(d.ov.cfg.HideBelowFPS))
	d.ctl("STATIC", "FPS", 0, 260, fpsY+4, 32, 20, 0)

	if d.ov.cfg.HideWhenIdle {
		procSendMessageW.Call(d.hideChk, bmSetcheck, bstChecked, 0)
	} else {
		procEnableWindow.Call(d.hideEd, 0) // no threshold while unchecked
	}

	appY := visY + boxH(rowH, 2, ctlH) + gap
	group("Appearance", 8, appY, 300, boxH(rowH, 6, ctlH)) // size, colors and position of the box

	for r, idx := range [6]int32{0, 2, 3, 4, 5, 6} { // Position, Text size, Text color, Outline, Background, Layout
		d.comboAt(idx, appY+groupPadT+rowH*int32(r), 20, 112, 184)
	}

	d.syncBg()
	d.syncOutline()

	// Temperature warning: the GPU temperature the temp value turns red at
	tmpY := appY + boxH(rowH, 6, ctlH) + gap
	group("Temperature warning", 8, tmpY, 300, boxH(0, 1, 26))
	d.ctl("STATIC", "GPU", 0, 20, tmpY+groupPadT+4, 88, 20, 0)

	d.tempEd = edit(112, tmpY+groupPadT, 60, idTemp)
	setWinText(d.tempEd, strconv.Itoa(d.ov.cfg.TempWarn))
	d.ctl("STATIC", "°C", 0, 180, tmpY+groupPadT+4, 40, 20, 0)

	// Right column: Exclusions over Spacing
	const listH = int32(220)

	excY := int32(8)
	group("Exclusions", 332, excY, 300, boxH(0, 1, listH)) // apps the overlay never shows on

	treeStyle := uintptr(wsBorder | wsTabStop | tvsShowselAlways | tvsFullRowSelect)
	d.exclList = d.ctl("SysTreeView32", "", treeStyle, 344, excY+groupPadT, 276, listH, int32(idList))
	// TVS_CHECKBOXES goes on after creation and before populating, or the
	// boxes can come up unchecked (the docs' timing note)
	procSetWindowLongW.Call(d.exclList, gwlStyle, uintptr(wsChild|wsVisible|treeStyle|tvsCheckboxes))
	procSendMessageW.Call(d.exclList, tvmSetIndent, 1, 0)

	d.addApps = windowedApps()
	for _, a := range d.addApps {
		t, _ := syscall.UTF16PtrFromString(a.label)
		ins := tvInsert{After: tviLast, Item: tvItem{Mask: tvifText, PszText: t}}
		h, _, _ := procSendMessageW.Call(d.exclList, tvmInsertItemW, 0, uintptr(unsafe.Pointer(&ins)))
		if h != 0 && d.ov.cfg.excludes(a.name) {
			it := tvItem{Mask: tvifState | tvifHandle, HItem: h, State: tvStateChecked, StateMask: tvisStateImageMask}
			procSendMessageW.Call(d.exclList, tvmSetItemW, 0, uintptr(unsafe.Pointer(&it)))
		}
	}

	spcY := excY + boxH(0, 1, listH) + gap
	group("Spacing", 332, spcY, 300, boxH(rowH, 3, ctlH)) // gaps around and between

	for r, idx := range [3]int32{7, 8, 9} { // Margin, Inner margin, Item spacing
		d.comboAt(idx, spcY+groupPadT+rowH*int32(r), 344, 436, 184)
	}

	// Run at startup: a checkbox over the OS's own autostart entry. The OS
	// entry is the state, so there is no config.json field to keep in sync.
	sty := spcY + boxH(rowH, 3, ctlH) + gap
	group("Startup", 332, sty, 300, boxH(0, 1, ctlH))

	d.strtChk = d.ctl("BUTTON", "Run at startup", bsAutocheckbox|wsTabStop, 344, sty+groupPadT, 276, ctlH, idStrt)
	if startupEnabled() {
		procSendMessageW.Call(d.strtChk, bmSetcheck, bstChecked, 0)
	}

	// Full width: Offsets, Metrics, Close
	offY := max(tmpY+boxH(0, 1, 26), sty+boxH(0, 1, ctlH)) + gap
	group("Offsets (px)", 8, offY, 624, boxH(0, 1, 26))

	ptrs := offPtrs(&d.ov.cfg)
	for i := range offLabels {
		x := int32(18 + i*155)
		d.ctl("STATIC", offLabels[i], 0, x, offY+groupPadT+4, 48, 20, 0)

		d.edits[i] = edit(x+48, offY+groupPadT, 60, int32(idOff+i))
		setWinText(d.edits[i], strconv.Itoa(int(*ptrs[i])))
	}

	metY := offY + boxH(0, 1, 26) + gap
	group("Metrics", 8, metY, 624, boxH(23, 4, ctlH))

	mptrs := d.ov.cfg.metricPtrs()
	for i, label := range metricLabels {
		x := int32(20 + (i/4)*204)
		y := metY + groupPadT + int32(i%4)*23
		d.checks[i] = d.ctl("BUTTON", label, bsAutocheckbox|wsTabStop, x, y, 190, ctlH, int32(idCheck+i))
		if *mptrs[i] {
			procSendMessageW.Call(d.checks[i], bmSetcheck, bstChecked, 0)
		}
	}

	d.ctl("BUTTON", "Close", bsPushbutton|wsTabStop, 272, metY+boxH(23, 4, ctlH)+gap, 96, 30, idClose)

	d.built = true // from here on, the check-list's notifications mean a real toggle
}

// comboAt creates combo row i at y: label at lx, combo at cx (cw wide).
func (d *settingsDlg) comboAt(i, y, lx, cx, cw int32) {
	def := &comboDefs[i]
	d.ctl("STATIC", def.label, 0, lx, y+4, 88, 20, 0)

	cb := d.ctl("COMBOBOX", "", cbsDropdownlist|wsTabStop|wsVScroll, cx, y, cw, 400, int32(idCombo+i))
	d.combos[i] = cb
	for _, o := range def.opts {
		t, _ := syscall.UTF16PtrFromString(o)
		procSendMessageW.Call(cb, cbAddstring, 0, uintptr(unsafe.Pointer(t)))
	}

	procSendMessageW.Call(cb, cbSetcursel, uintptr(def.cur(&d.ov.cfg)), 0)
}

func (d *settingsDlg) ctl(class, text string, style uintptr, x, y, w, h, id int32) uintptr {
	c, _ := syscall.UTF16PtrFromString(class)
	t, _ := syscall.UTF16PtrFromString(text)
	hwnd, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(c)), uintptr(unsafe.Pointer(t)),
		uintptr(wsChild|wsVisible|style), uintptr(x), uintptr(y), uintptr(w), uintptr(h),
		d.hwnd, uintptr(id), hInstance(), 0)
	if hwnd != 0 {
		procSendMessageW.Call(hwnd, wmSetfont, d.font, 1)
	}

	return hwnd
}

// clampOff: text → 0-9999 (empty or garbage → 0).
func clampOff(s string) int {
	n, _ := strconv.Atoi(s)
	return min(max(n, 0), maxOff)
}

func atoiOr0(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// winText: current text of a control (512: the exclusion list is free text).
func winText(hwnd uintptr) string {
	var buf [512]uint16

	n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf[:n])
}

func setWinText(hwnd uintptr, s string) {
	t, _ := syscall.UTF16PtrFromString(s)
	procSetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(t)))
}

// uintptrPtr: reinterpret lParam's bits as a pointer — WM_DRAWITEM /
// WM_MEASUREITEM hand us real pointers as LPARAM, but the direct
// uintptr → unsafe.Pointer conversion trips go vet's unsafeptr check.
func uintptrPtr(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}
