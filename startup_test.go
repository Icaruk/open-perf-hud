package main

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// Round-trip the unelevated path (HKCU Run key) against the live registry,
// under scratch names so the real entry is never touched. Elevated runs
// skip: there the enable path registers a scratch scheduled task.
func TestStartupRoundtrip(t *testing.T) {
	if windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("elevated: enabling would register a scheduled task")
	}

	oldValue, oldTask := startupValueName, taskName
	t.Cleanup(func() {
		startupValueName, taskName = oldValue, oldTask
		_ = setStartup(false)
	})

	startupValueName, taskName = "OpenPerfHudTest", "OpenPerfHudTest"

	if err := setStartup(true); err != nil {
		t.Fatalf("setStartup(true): %v", err)
	}

	if !startupEnabled() {
		t.Fatal("startupEnabled() = false after setStartup(true)")
	}

	if err := setStartup(false); err != nil {
		t.Fatalf("setStartup(false): %v", err)
	}

	if startupEnabled() {
		t.Fatal("startupEnabled() = true after setStartup(false)")
	}
}

// The XML the task is registered from: the defaults that would break an
// always-on overlay (battery, time limit) and the elevation bits.
func TestBuildTaskXML(t *testing.T) {
	xml := buildTaskXML("S-1-5-21-1000-500", `C:\Dev\this & that\app.exe`)

	for _, want := range []string{
		"S-1-5-21-1000-500",
		`C:\Dev\this &amp; that\app.exe`,
		"<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>",
		"<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>",
		"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>",
		"<RunLevel>HighestAvailable</RunLevel>",
		"<LogonType>InteractiveToken</LogonType>",
	} {
		if !strings.Contains(xml, want) {
			t.Errorf("task XML missing %q", want)
		}
	}
}
