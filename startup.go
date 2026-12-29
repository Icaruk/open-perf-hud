package main

// "Run at startup": the standard autostart, what EcoPaste's plugin does
// too. Two mechanisms, one per machine. The HKCU Run key while the process
// runs unelevated: there ETW started without admin, so a plain launch
// needs no UAC and the key is the whole story. A Task Scheduler logon task
// with RunLevel Highest while it runs elevated (the machine demanded admin
// for ETW): the key would launch it unelevated and show a UAC prompt at
// every login, the task starts elevated with no prompt at all.

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	runKeyPath    = `Software\Microsoft\Windows\CurrentVersion\Run`
	mbIconWarning = 0x30
)

// The registry value and the logon task share a name. Vars, not consts:
// tests point them at scratch entries so the live ones stay untouched.
var (
	startupValueName = "OpenPerfHud"
	taskName         = "OpenPerfHud"
)

var procMessageBoxW = moduser32.NewProc("MessageBoxW")

// startupEnabled: is any of the two autostart entries in place?
func startupEnabled() bool {
	return runKeyExists() || taskExists()
}

// setStartup enables or disables autostart. Enabling picks the mechanism
// the launch context predicts: elevated (the machine needs admin for ETW)
// gets the task so login never prompts, anything else the plain Run key.
// Disabling removes both entries, whichever is present.
func setStartup(on bool) error {
	if !on {
		if err := deleteRunKey(); err != nil {
			return err
		}

		return deleteTask()
	}

	if windows.GetCurrentProcessToken().IsElevated() {
		if err := createTask(); err != nil {
			return err
		}

		// both entries together would launch the exe twice at logon
		_ = deleteRunKey()

		return nil
	}

	return writeRunKey()
}

// runKeyExists / writeRunKey / deleteRunKey: the HKCU Run entry, a quoted
// exe path (paths with spaces). No admin: HKCU is the user's own hive.
func runKeyExists() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}

	defer k.Close()

	s, _, err := k.GetStringValue(startupValueName)
	return err == nil && s != ""
}

func writeRunKey() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}

	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}

	defer k.Close()

	return k.SetStringValue(startupValueName, `"`+exe+`"`)
}

func deleteRunKey() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return err
	}

	defer k.Close()

	if err := k.DeleteValue(startupValueName); err != registry.ErrNotExist {
		return err
	}

	return nil
}

// taskExists: the exit code alone (the output text is localized).
func taskExists() bool {
	return runSchtasks("/Query", "/tn", taskName) == nil
}

// deleteTask removes the logon task. A task registered by an elevated
// instance cannot be deleted from a plain one: retry through UAC rather
// than fail the toggle. Declining that prompt surfaces as an error, and
// the checkbox reverts.
func deleteTask() error {
	if !taskExists() {
		return nil
	}

	if err := runSchtasks("/Delete", "/tn", taskName, "/f"); err == nil {
		return nil
	}

	return runElevated("schtasks.exe", `/Delete /tn `+taskName+` /f`)
}

// createTask registers the logon task. XML, not schtasks flags: the two
// defaults the CLI cannot change both break an always-on overlay (no start
// on battery, killed after 72 h). UTF-16: the encoding Task Scheduler
// itself writes.
func createTask() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}

	sid, err := userSID()
	if err != nil {
		return err
	}

	path := filepath.Join(os.TempDir(), fmt.Sprintf("oph-task-%d.xml", os.Getpid()))
	if err := writeUTF16File(path, buildTaskXML(sid, exe)); err != nil {
		return err
	}

	defer os.Remove(path)

	return runSchtasks("/Create", "/tn", taskName, "/xml", path, "/f")
}

// runSchtasks runs schtasks with no console window: it is a console app,
// and a -H windowsgui parent would otherwise flash one on screen (and
// stall the Settings dialog while that terminal cold-starts).
func runSchtasks(args ...string) error {
	c := exec.Command("schtasks", args...)
	c.SysProcAttr = &windows.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}

	return c.Run()
}

// buildTaskXML: a logon trigger for this user, an interactive token (the
// overlay needs the desktop), highest available privileges, and no battery
// or time limits. SIDs instead of account names: names change, SIDs don't.
func buildTaskXML(sid, exe string) string {
	return fmt.Sprintf(taskXML, sid, sid, xmlEscape(exe))
}

const taskXML = `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <Triggers>
    <LogonTrigger><UserId>%s</UserId></LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>%s</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
  </Settings>
  <Actions Context="Author">
    <Exec><Command>%s</Command></Exec>
  </Actions>
</Task>
`

// xmlEscape: an exe path containing "&" would break the XML.
var xmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

func xmlEscape(s string) string {
	return xmlEscaper.Replace(s)
}

// userSID: SID of the user running the process.
func userSID() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}

	return u.User.Sid.String(), nil
}

// writeUTF16File writes s as UTF-16LE with a BOM.
func writeUTF16File(path, s string) error {
	u := utf16.Encode([]rune(s))

	b := make([]byte, 2+2*len(u))
	binary.LittleEndian.PutUint16(b[0:2], 0xFEFF)

	for i, v := range u {
		binary.LittleEndian.PutUint16(b[2+2*i:], v)
	}

	return os.WriteFile(path, b, 0o600)
}

// runElevated runs an external command with UAC (the relaunch elevate()
// uses). Returns an error when the user declines the prompt.
func runElevated(exe, params string) error {
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)

	var args *uint16

	if params != "" {
		args, _ = windows.UTF16PtrFromString(params)
	}

	return windows.ShellExecute(0, verb, file, args, nil, 1 /*SW_SHOWNORMAL*/)
}

// startupErr: tell the user the toggle failed (UAC declined, Task
// Scheduler down): a silently reverting checkbox would read as a bug.
func startupErr(err error) {
	text, _ := windows.UTF16PtrFromString("Could not change Run at startup: " + err.Error())
	caption, _ := windows.UTF16PtrFromString("Open Perf HUD")

	procMessageBoxW.Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(caption)), mbIconWarning)
}
