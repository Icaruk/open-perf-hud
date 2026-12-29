# Screenshot of the Settings window -> docs/settings.png.
# Runs the overlay from a temp dir with a demo config (every metric on) so
# the shot is deterministic; closes any running instance first.
# Usage: task settings-shot
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Drawing

Stop-Process -Name open-perf-hud -Force -ErrorAction SilentlyContinue
Start-Sleep -Milliseconds 700 # let the process and its ETW session go away

$tmp = Join-Path $env:TEMP 'oph-settings-shot'
New-Item -ItemType Directory -Force -Path $tmp | Out-Null
Copy-Item .\open-perf-hud.exe $tmp -Force
@'
{ "metrics": { "name": true, "fps": true, "api": true, "cpuPct": true, "gpuPct": true,
  "gpuTemp": true, "vramPct": true, "vramGB": true, "ramPct": true, "ramGB": true } }
'@ | Set-Content (Join-Path $tmp 'config.json')

$p = Start-Process -PassThru -FilePath (Join-Path $tmp 'open-perf-hud.exe') -WorkingDirectory $tmp -ArgumentList '--settings'
Start-Sleep -Seconds 2

Add-Type @'
using System;
using System.Text;
using System.Runtime.InteropServices;
public class Shot {
    public delegate bool EnumProc(IntPtr h, IntPtr l);
    [DllImport("user32.dll")] public static extern bool EnumWindows(EnumProc p, IntPtr l);
    [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr h, out uint pid);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern int GetClassName(IntPtr h, StringBuilder s, int n);
    [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr h);
    [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out RECT r);
    [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr h);
    public struct RECT { public int Left, Top, Right, Bottom; }

    // FindWindow is unreliable from some shells (it even misses Progman);
    // walking EnumWindows by process id + class always works. Only a
    // visible window counts: an unpainted one would capture the screen
    // behind it instead of the dialog.
    public static IntPtr FindSettings(uint pid) {
        IntPtr found = IntPtr.Zero;
        EnumWindows(delegate(IntPtr h, IntPtr l) {
            uint p; GetWindowThreadProcessId(h, out p);
            if (p != pid) return true;
            var sb = new StringBuilder(256);
            GetClassName(h, sb, 256);
            if (sb.ToString() == "OpenPerfHudSettings" && IsWindowVisible(h)) { found = h; return false; }
            return true;
        }, IntPtr.Zero);
        return found;
    }
}
'@

$h = [IntPtr]::Zero
for ($i = 0; $i -lt 40 -and $h -eq [IntPtr]::Zero; $i++) {
    Start-Sleep -Milliseconds 250
    if ($p.HasExited) { throw "app exited while starting (code $($p.ExitCode))" }
    $h = [Shot]::FindSettings([uint32]$p.Id)
}
if ($h -eq [IntPtr]::Zero) { Stop-Process -Id $p.Id -Force; throw 'Settings window not found' }

$r = New-Object Shot+RECT
[Shot]::GetWindowRect($h, [ref]$r) | Out-Null
$w = $r.Right - $r.Left
$ht = $r.Bottom - $r.Top

# Screen grab, not PrintWindow: the window only has the real DWM frame
# (rounded corners on Windows 11, correct caption) on screen, and PrintWindow
# draws it without any of that. The dialog is foregrounded and nothing is
# assumed about what was behind it.
[Shot]::SetForegroundWindow($h) | Out-Null

# A visible window is not necessarily painted yet: right after a build, with
# the exe cold, the first frame can take longer than any fixed sleep, and a
# grab then captures whatever is behind the dialog. Verify the bitmap really
# is the dialog (mostly white) and retry until it is.
$bmp = $null
for ($i = 0; $i -lt 10; $i++) {
    Start-Sleep -Milliseconds 400
    $bmp = New-Object System.Drawing.Bitmap($w, $ht)
    $g = [System.Drawing.Graphics]::FromImage($bmp)
    $g.CopyFromScreen($r.Left, $r.Top, 0, 0, (New-Object System.Drawing.Size($w, $ht)))
    $g.Dispose()

    $white = 0; $n = 0
    for ($y = 0; $y -lt $ht; $y += 8) {
        for ($x = 0; $x -lt $w; $x += 8) {
            $c = $bmp.GetPixel($x, $y); $n++
            if ($c.R -ge 250 -and $c.G -ge 250 -and $c.B -ge 250) { $white++ }
        }
    }

    if ($white / $n -gt 0.5) { break }
    $bmp.Dispose(); $bmp = $null
}

if ($null -eq $bmp) { Stop-Process -Id $p.Id -Force; throw 'the dialog never showed up in the grab' }

New-Item -ItemType Directory -Force -Path .\docs | Out-Null
$bmp.Save('.\docs\settings.png', [System.Drawing.Imaging.ImageFormat]::Png)
$bmp.Dispose()

Stop-Process -Id $p.Id -Force
Write-Output "docs/settings.png ($w x $ht)"
