# Marking a person with "@": opens a conversation in the ordinary window, types into its
# field the way the keyboard does and takes pictures of the list of people. Nothing is sent.
# Usage: powershell -NoProfile -ExecutionPolicy Bypass -File tools\mention_test.ps1 -Exe build\linnet.exe -DataDir .local\data-ui-test -OutDir .local\shots [-Row 200] [-X 0 -Y 0] [-Theme light|dark]
param([string]$Exe, [string]$DataDir, [string]$OutDir, [int]$Row = 200, [string]$Type = "@", [string]$Theme = "light", [string]$Name = "wzmianka")
$ErrorActionPreference = "Stop"
Add-Type -AssemblyName System.Drawing
Add-Type -ReferencedAssemblies System.Drawing @"
using System;
using System.Runtime.InteropServices;
public class RX {
  [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr h, uint m, IntPtr w, IntPtr l);
  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr h, out RECT r);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern IntPtr FindWindowEx(IntPtr p, IntPtr a, string c, string t);
  [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr h, out uint pid);
  [DllImport("user32.dll")] public static extern bool SetWindowPos(IntPtr h, IntPtr after, int x, int y, int w, int hh, uint f);
  [DllImport("user32.dll")] public static extern bool SetProcessDPIAware();
  public struct RECT { public int L, T, R, B; }
}
"@
[RX]::SetProcessDPIAware() | Out-Null
$settings = '{"toasts":false,"body":true,"background":true,"show_mem":true,"dnd":false,"head_preview":false,"sound":false,"theme":"' + $Theme + '","head_mode":"","heads":[]}'
[IO.File]::WriteAllText((Join-Path $DataDir "settings.json"), $settings)
$env:MLITE_KEEPHOVER = "1"
$p = Start-Process -FilePath $Exe -ArgumentList @("-data-dir", "`"$DataDir`"", "-self", "999", "-offline") -PassThru
try {
  Start-Sleep -Seconds 4
  $main = [IntPtr]::Zero; $w = [IntPtr]::Zero
  for ($i = 0; $i -lt 300; $i++) {
    $w = [RX]::FindWindowEx([IntPtr]::Zero, $w, "MliteMain", [NullString]::Value)
    if ($w -eq [IntPtr]::Zero) { break }
    $wpid = 0; [RX]::GetWindowThreadProcessId($w, [ref]$wpid) | Out-Null
    if ($wpid -eq $p.Id) { $main = $w; break }
  }
  if ($main -eq [IntPtr]::Zero) { throw "brak okna" }
  function Rect($h) { $r = New-Object RX+RECT; [RX]::GetWindowRect($h, [ref]$r) | Out-Null; return $r }
  function Shot($file) {
    $q = Rect $main
    $bmp = New-Object System.Drawing.Bitmap ($q.R - $q.L), ($q.B - $q.T)
    $g = [System.Drawing.Graphics]::FromImage($bmp); $g.CopyFromScreen($q.L, $q.T, 0, 0, $bmp.Size)
    $g.Dispose(); $bmp.Save((Join-Path $OutDir "$file.png"), [System.Drawing.Imaging.ImageFormat]::Png); $bmp.Dispose()
    "zrzut $file.png"
  }
  [RX]::SetWindowPos($main, [IntPtr](-1), 100, 60, 1100, 760, 0x0010) | Out-Null
  Start-Sleep -Milliseconds 600
  $list = [RX]::FindWindowEx($main, [IntPtr]::Zero, "MliteList", [NullString]::Value)
  $at = [IntPtr](($Row -shl 16) -bor 120)
  [RX]::PostMessage($list, 0x0201, [IntPtr]1, $at) | Out-Null; [RX]::PostMessage($list, 0x0202, [IntPtr]::Zero, $at) | Out-Null
  Start-Sleep -Milliseconds 1200
  $view = [RX]::FindWindowEx($main, [IntPtr]::Zero, "MliteView", [NullString]::Value)
  $m = Rect $main; $v = Rect $view
  "widok zaczyna sie w oknie: {0},{1}" -f ($v.L - $m.L), ($v.T - $m.T)
  $input = [IntPtr]::Zero; $low = -1; $e = [IntPtr]::Zero
  for ($i = 0; $i -lt 20; $i++) {   # the field of the conversation is the lowest edit of the window
    $e = [RX]::FindWindowEx($main, $e, "Edit", [NullString]::Value)
    if ($e -eq [IntPtr]::Zero) { break }
    $q = Rect $e
    if ($q.T -gt $low) { $low = $q.T; $input = $e }
  }
  if ($input -eq [IntPtr]::Zero) { throw "brak pola" }
  [RX]::PostMessage($input, 0x0007, [IntPtr]::Zero, [IntPtr]::Zero) | Out-Null
  foreach ($ch in $Type.ToCharArray()) { [RX]::PostMessage($input, 0x0102, [IntPtr][int]$ch, [IntPtr]::Zero) | Out-Null; Start-Sleep -Milliseconds 120 }
  Start-Sleep -Milliseconds 700
  Shot "$Name-1-lista"
  [RX]::PostMessage($input, 0x0100, [IntPtr]0x28, [IntPtr]::Zero) | Out-Null   # the arrow down
  Start-Sleep -Milliseconds 300
  [RX]::PostMessage($input, 0x0100, [IntPtr]0x09, [IntPtr]::Zero) | Out-Null   # Tab takes the person
  Start-Sleep -Milliseconds 600
  Shot "$Name-2-wybrana"
  $p.Refresh(); "program dziala: {0}" -f (-not $p.HasExited)
} finally {
  if (-not $p.HasExited) { Stop-Process -Id $p.Id -Force }
  Remove-Item (Join-Path $DataDir "settings.json") -ErrorAction SilentlyContinue
}
