# Opens the built app next to a stand-in for Discord and takes screenshots. For CI only.
$ErrorActionPreference = 'Stop'
if (-not $env:CI) { throw 'This script installs a fake Discord. Run it in CI only.' }

Add-Type -AssemblyName System.Windows.Forms, System.Drawing
Add-Type @'
using System; using System.Runtime.InteropServices; using System.Text;
public static class Win {
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern IntPtr FindWindow(string c, string t);
  [DllImport("user32.dll")] public static extern IntPtr GetDlgItem(IntPtr w, int id);
  [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr w, uint m, IntPtr a, IntPtr b);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetWindowText(IntPtr w, StringBuilder s, int n);
  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr w);
  public static string Text(IntPtr w) { var s = new StringBuilder(200); GetWindowText(w, s, 200); return s.ToString(); }
}
'@

function Save-Screen($name) {
  $area = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
  $image = New-Object System.Drawing.Bitmap $area.Width, $area.Height
  [System.Drawing.Graphics]::FromImage($image).CopyFromScreen($area.Location, [System.Drawing.Point]::Empty, $area.Size)
  $image.Save("$PWD/build/$name.png")
}

function Wait-For($what, [scriptblock]$condition) {
  foreach ($i in 1..60) { if (& $condition) { Write-Host "ok: $what"; return }; Start-Sleep -Milliseconds 500 }
  Save-Screen 'failure'
  throw "timed out: $what (main button: $([Win]::Text($script:button)))"
}

$fake = "$env:LOCALAPPDATA\Discord\app-1.0.0"
New-Item -ItemType Directory -Force $fake | Out-Null
Set-Content "$env:RUNNER_TEMP\fake.go" "package main`nimport `"time`"`nfunc main() { time.Sleep(time.Hour) }"
go build -o "$fake\Discord.exe" "$env:RUNNER_TEMP\fake.go"

$hosts = "$env:SystemRoot\System32\drivers\etc\hosts"
$original = [IO.File]::ReadAllText($hosts)
$app = Start-Process "$PWD\build\DiscordDPI.exe" -PassThru
$window = $button = [IntPtr]::Zero
Wait-For 'window opens' { $script:window = [Win]::FindWindow('DiscordDPIWindow', 'DiscordDPI'); $script:window -ne [IntPtr]::Zero }
$button = [Win]::GetDlgItem($window, 1)
[Win]::SetForegroundWindow($window) | Out-Null
Start-Sleep 1
Save-Screen '1-closed'
[System.Drawing.Icon]::ExtractAssociatedIcon("$PWD\build\DiscordDPI.exe").ToBitmap().Save("$PWD/build/icon.png")

[Win]::PostMessage($window, 0x0111, [IntPtr]1, $button) | Out-Null
Wait-For 'Discord is connected' { [Win]::Text($button) -eq 'Kapat' }
if (-not (Get-Process Discord -ErrorAction SilentlyContinue)) { throw 'Discord was not opened' }
$settings = Get-Content "$env:LOCALAPPDATA\DiscordDPI\settings.json" | ConvertFrom-Json
$listening = Get-NetTCPConnection -State Listen -LocalPort $settings.port
if ($listening.LocalAddress -ne '127.0.0.1') { throw "engine listens on $($listening.LocalAddress)" }
$code = curl.exe -s -o NUL -w '%{http_code}' -x "http://127.0.0.1:$($settings.port)" https://discord.com/api/v10/gateway
Write-Host "strategy $($settings.strategy), Discord through the engine: HTTP $code"
if ($code -ne '200') { throw 'Discord cannot be reached' }
# Discord opens many connections at once when it starts.
$burst = curl.exe -s -Z --parallel-immediate --parallel-max 50 -x "http://127.0.0.1:$($settings.port)" -o NUL -w '%{http_code}\n' 'https://discord.com/api/v10/gateway?[1-50]' --no-keepalive --http1.1
$lost = @($burst | Where-Object { $_ -eq '000' }).Count
Write-Host "burst: $(@($burst).Count) connections, $lost lost"
if ($lost -or @($burst).Count -ne 50) { throw 'connections were lost' }
Start-Sleep 4
Get-Content "$env:LOCALAPPDATA\DiscordDPI\durum.txt" -Encoding utf8 | Write-Host
Save-Screen '2-connected'

Start-Process "$PWD\build\DiscordDPI.exe" -Wait
# The administrator helper has the same program name.
if (@(Get-CimInstance Win32_Process -Filter "Name='DiscordDPI.exe'" | Where-Object CommandLine -notlike '*--redirect*').Count -ne 1) { throw 'a second copy stayed open' }
Write-Host 'ok: single instance'

Stop-Process -Name Discord -Force
Wait-For 'closed Discord is noticed' { [Win]::Text($button) -ne 'Kapat' }

$app.Kill()
Wait-For 'engine ends with a killed app' { -not (Get-Process ciadpi -ErrorAction SilentlyContinue) }
Wait-For 'hosts file is as before' { [IO.File]::ReadAllText($hosts) -eq $original }
