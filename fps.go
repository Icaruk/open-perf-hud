package main

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/tekert/goetw/etw"
)

// Present providers and events (GameTechDev/PresentMon manifests, MIT).
const (
	provDXGI    = "{CA11C036-0102-4A2D-A6AD-F03CFED5D3C9}"
	provD3D9    = "{783ACA0A-790E-4D7F-8451-AA850511C6B9}"
	provDxgKrnl = "{802EC45A-1E99-4B83-9920-87C98277BA9D}"

	kwDXGI       = 0x8000000000000002 // Analytic|Events
	kwD3D9       = 0x8000000000000002
	kwDxgPresent = 0x8000000 // DxgKrnl "Present"
)

const (
	// We count Stop/Detailed events: on Win11 the game emits Present_Stop but
	// Present_Start never fires (verified with --probe); Stop = 1 per Present,
	// always. 0xD7 is the kernel path (Vulkan/OpenGL). The tracker's 2ms dedup
	// absorbs the runtime+kernel overlap of the same present.
	dxgiPresentStop     = 0x2B
	dxgiMPOPresentStop  = 0x38
	d3d9PresentStop     = 0x2
	dxgPresentHistStart = 0xAB // Win10
	dxgPresentHistDet   = 0xD7 // PresentHistoryDetailed_Start, Win11
)

// dxgKrnlGUID parsed once for the consumer hot path (kernel-event test).
var dxgKrnlGUID = func() (g etw.GUID) {
	p, err := etw.ParseGUID(provDxgKrnl)
	if err != nil {
		panic(err) // constant string, can only fail if typoed at compile time
	}

	return *p
}()

// d3d9GUID parsed once for the consumer hot path (D3D9-event test).
var d3d9GUID = func() (g etw.GUID) {
	p, err := etw.ParseGUID(provD3D9)
	if err != nil {
		panic(err) // constant string, can only fail if typoed at compile time
	}

	return *p
}()

// provClass: which provider a PID's present events came from; used both for
// the fallback gate (runtime vs kernel) and for the "Graphics API" metric.
// Higher = more specific (kept when both are seen).
type provClass uint8

const (
	clsNone   provClass = iota
	clsKernel           // DxgKrnl only: Vulkan/OpenGL present path
	clsDXGI             // DXGI: Direct3D 10/11/12
	clsD3D9             // Direct3D 9
)

// runtimeGate: while a PID's runtime (DXGI/D3D9) stream is live, its DxgKrnl
// events are mirrors of the same presents (plus DWM composition noise) and are
// ignored. If runtime goes silent this long — a presentation-mode switch, or
// Vulkan/OpenGL games that never emit runtime events — kernel becomes the
// fallback channel.
const runtimeGate = 1500 * time.Millisecond

// FPSTracker counts Present events per PID in a 1s sliding window.
type FPSTracker struct {
	mu     sync.Mutex
	events map[uint32][]time.Time
	lastR  map[uint32]time.Time // last runtime (DXGI/D3D9) present
	lastK  map[uint32]time.Time // last kernel (DxgKrnl) present
	cls    map[uint32]provClass // highest provider class seen for the PID
}

// add records a Present event; cls says which provider it came from.
//
// Never pair the two streams by time: unrelated kernel events (composition/
// flip activity in the game's context) can land just before a real runtime
// present, and a "<2ms = same frame" rule then drops REAL frames — the
// persistent undercount (40 instead of 60) reported in Outer Wilds. Instead:
//
//   - Runtime events ALWAYS count and refresh lastR.
//   - Kernel events count only when runtime has been silent for runtimeGate
//     (fallback channel), with a 2ms kernel-kernel dedup for bursts.
//
// ponytail: kernel-only games (Vulkan/OpenGL) still dedup <2ms kernel pairs —
// ceiling ~500 FPS, same as before.
func (t *FPSTracker) add(pid uint32, ts time.Time, cls provClass) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if cls > t.cls[pid] {
		t.cls[pid] = cls
	}

	kernel := cls == clsKernel
	if kernel {
		if ts.Sub(t.lastR[pid]) < runtimeGate {
			return // runtime stream alive: mirror or DWM noise, ignore
		}

		if ts.Sub(t.lastK[pid]) < 2*time.Millisecond {
			return // kernel-only burst
		}

		t.lastK[pid] = ts
	} else {
		t.lastR[pid] = ts
	}

	ev := append(t.events[pid], ts)
	cut := 0
	for cut < len(ev) && ts.Sub(ev[cut]) > time.Second {
		cut++
	}

	t.events[pid] = ev[cut:]
	// ponytail: cleanup by size, enough for long sessions
	if len(t.events) > 256 {
		for p, evs := range t.events {
			if len(evs) == 0 || ts.Sub(evs[len(evs)-1]) > 30*time.Second {
				delete(t.events, p)
				delete(t.lastR, p)
				delete(t.lastK, p)
				delete(t.cls, p)
			}
		}
	}
}

// FPS frames of pid in the last second.
func (t *FPSTracker) FPS(pid uint32) int {
	now := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()

	ev := t.events[pid]
	cut := 0
	for cut < len(ev) && now.Sub(ev[cut]) > time.Second {
		cut++
	}

	ev = ev[cut:]
	if cut > 0 {
		t.events[pid] = ev
	}

	return len(ev)
}

// Class returns the highest provider class seen for pid (clsNone if never).
func (t *FPSTracker) Class(pid uint32) provClass {
	t.mu.Lock()
	defer t.mu.Unlock()

	return t.cls[pid]
}

func presentProvider(guidStr string, kw uint64, ids ...uint16) (etw.Provider, error) {
	g, err := etw.ParseGUID(guidStr)
	if err != nil {
		return etw.Provider{}, fmt.Errorf("GUID %s: %w", guidStr, err)
	}

	p := etw.Provider{
		GUID:            *g,
		Name:            guidStr,
		EnableLevel:     0xff,
		MatchAnyKeyword: kw,
	}
	if len(ids) > 0 {
		p.Filters = append(p.Filters, etw.NewEventIDFilter(true, ids...))
	}

	return p, nil
}

// providerDefs: the 3 Present providers. With filtered=true adds the event-ID
// filter (counting); without it all events arrive (probe).
var providerDefs = []struct {
	name string
	guid string
	kw   uint64
	ids  []uint16
}{
	{"DXGI", provDXGI, kwDXGI, []uint16{dxgiPresentStop, dxgiMPOPresentStop}},
	{"D3D9", provD3D9, kwD3D9, []uint16{d3d9PresentStop}},
	{"DxgKrnl", provDxgKrnl, kwDxgPresent, []uint16{dxgPresentHistStart, dxgPresentHistDet}},
}

func providers(filtered bool) ([]etw.Provider, error) {
	var out []etw.Provider

	for _, d := range providerDefs {
		ids := d.ids
		if !filtered {
			ids = nil
		}

		p, err := presentProvider(d.guid, d.kw, ids...)
		if err != nil {
			return nil, err
		}

		out = append(out, p)
	}

	return out, nil
}

// StartFPS creates the ETW session (admin required) and a background consumer.
// Returns the tracker and a cleanup func.
func StartFPS(ctx context.Context) (*FPSTracker, func(), error) {
	tracker := &FPSTracker{
		events: make(map[uint32][]time.Time),
		lastR:  make(map[uint32]time.Time),
		lastK:  make(map[uint32]time.Time),
		cls:    make(map[uint32]provClass),
	}

	provs, err := providers(true)
	if err != nil {
		return nil, nil, err
	}

	s := etw.NewRealTimeSession("OpenPerfHudFPS")
	// Default buffers lose events when a game presents in bursts; 32/64 removes
	// that loss class (LostEvents is printed by --probe).
	props := s.TraceProperties()
	props.MinimumBuffers = 32
	props.MaximumBuffers = 64
	for _, p := range provs {
		if err := s.EnableProvider(p); err != nil {
			return nil, nil, fmt.Errorf("ETW enable %s: %w", p.Name, err)
		}
	}

	c := etw.NewConsumer(ctx)
	c.FromSessions(s)

	c.EventRecordCallback = func(er *etw.EventRecord) bool {
		switch er.EventHeader.ProviderId {
		case dxgKrnlGUID:
			tracker.add(er.EventHeader.ProcessId, er.Timestamp(), clsKernel)
		case d3d9GUID:
			tracker.add(er.EventHeader.ProcessId, er.Timestamp(), clsD3D9)
		default:
			tracker.add(er.EventHeader.ProcessId, er.Timestamp(), clsDXGI)
		}

		return false
	}
	if err := c.Start(); err != nil {
		return nil, nil, fmt.Errorf("ETW consumer: %w", err)
	}

	cleanup := func() {
		c.Stop()
		s.Stop()
	}
	return tracker, cleanup, nil
}

// runProbe: enables the 3 providers WITHOUT an ID filter and histograms what
// arrives. Empirical verification of the Present IDs (run as admin with a game
// open).
func runProbe(d time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()

	var mu sync.Mutex

	hist := make(map[string]map[uint16]int)

	provs, err := providers(false)
	if err != nil {
		fmt.Println("error:", err)

		return
	}

	s := etw.NewRealTimeSession("OpenPerfHudProbe")
	for _, prov := range provs {
		if err := s.EnableProvider(prov); err != nil {
			fmt.Printf("ETW error (not admin?): %v\n", err)

			return
		}
	}

	c := etw.NewConsumer(ctx)
	c.FromSessions(s)

	shortNames := map[etw.GUID]string{}
	for _, p := range providerDefs {
		g, _ := etw.ParseGUID(p.guid)
		shortNames[*g] = p.name
	}

	c.EventRecordCallback = func(er *etw.EventRecord) bool {
		mu.Lock()

		name := shortNames[er.EventHeader.ProviderId]
		if name == "" {
			name = er.EventHeader.ProviderId.StringU()
		}

		m := hist[name]
		if m == nil {
			m = make(map[uint16]int)
			hist[name] = m
		}

		m[er.EventHeader.EventDescriptor.Id]++
		mu.Unlock()

		return false
	}
	if err := c.Start(); err != nil {
		fmt.Println("consumer error:", err)

		return
	}

	defer c.Stop()
	defer s.Stop()

	fmt.Printf("Open Perf HUD v%s — probing ETW events for %v (open/move a game or video)...\n", version, d)
	<-ctx.Done()

	mu.Lock()
	defer mu.Unlock()

	// Diagnostics: lost events point at buffer loss (fix: more buffers); the
	// 0x2B rate ≈ real FPS with the game in focus, to compare against the HUD.
	lost, buf := c.LostEvents.Load(), uint64(0)
	if tr, ok := c.GetTrace(s.TraceName()); ok {
		buf = tr.RTLostBuffer.Load()
	}

	fmt.Printf("\nLost events: %d (lost buffers: %d)\n", lost, buf)
	fmt.Printf("DXGI Present_Stop (0x2B): %.1f/s (≈FPS if the game is in focus)\n",
		float64(hist["DXGI"][dxgiPresentStop])/d.Seconds())

	if len(hist) == 0 {
		fmt.Println("0 events. Did you run as admin? Is anything presenting frames?")

		return
	}

	names := make([]string, 0, len(hist))
	for n := range hist {
		names = append(names, n)
	}

	sort.Strings(names)

	for _, n := range names {
		fmt.Println("\nProvider:", n)

		ids := make([]int, 0, len(hist[n]))
		for id := range hist[n] {
			ids = append(ids, int(id))
		}

		sort.Ints(ids)

		for _, id := range ids {
			fmt.Printf("  Id 0x%04X (%5d): %d events  %s\n", id, id, hist[n][uint16(id)], probeLabels[n][uint16(id)])
		}
	}
}

var probeLabels = map[string]map[uint16]string{
	"DXGI": {
		0x2A: "<-- Present_Start",
		0x2B: "Present_Stop",
		0x37: "<-- PresentMultiplaneOverlay_Start",
		0x38: "PresentMultiplaneOverlay_Stop",
	},
	"D3D9": {
		0x01: "<-- Present_Start",
		0x02: "Present_Stop",
	},
	"DxgKrnl": {
		0xAB: "<-- PresentHistory_Start",
		0xAC: "PresentHistory_Info",
		0xD7: "PresentHistoryDetailed_Start",
		0xB8: "Present_Info",
		0xA8: "Flip_Info",
		0xFC: "FlipMultiPlaneOverlay_Info",
	},
}
