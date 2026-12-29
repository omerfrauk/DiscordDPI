# Opens the real Discord while its programs cannot reach Discord directly. For CI only.
$ErrorActionPreference = 'Stop'
if (-not $env:CI) { throw 'This script installs Discord and changes the firewall. Run it in CI only.' }
Add-Type -AssemblyName System.Windows.Forms, System.Drawing

$root = "$env:LOCALAPPDATA\Discord"
$out = "$PWD\build\real"
New-Item -ItemType Directory -Force $out | Out-Null

function Save-Screen($name) {
  $area = [System.Windows.Forms.Screen]::PrimaryScreen.Bounds
  $image = New-Object System.Drawing.Bitmap $area.Width, $area.Height
  [System.Drawing.Graphics]::FromImage($image).CopyFromScreen($area.Location, [System.Drawing.Point]::Empty, $area.Size)
  $image.Save("$out\$name.png")
}

# Only programs in Discord's folder are blocked, so the engine still gets through.
function Block-Direct {
  Get-ChildItem $root -Recurse -Filter *.exe | ForEach-Object {
    if (-not (Get-NetFirewallRule -DisplayName "block $($_.FullName)" -ErrorAction SilentlyContinue)) {
      New-NetFirewallRule -DisplayName "block $($_.FullName)" -Direction Outbound -Action Block -Program $_.FullName `
        -RemoteAddress '1.0.0.0-126.255.255.255', '128.0.0.0-223.255.255.255', '2000::/3' | Out-Null
    }
  }
}

function Stop-Discord {
  Get-Process | Where-Object { $_.Path -like "$root\*" } | Stop-Process -Force -ErrorAction SilentlyContinue
  Start-Sleep 2
}

function Show-State($name) {
  Save-Screen $name
  Write-Host "=== $name"
  Get-CimInstance Win32_Process | Where-Object { $_.ExecutablePath -like "$root\*" } | ForEach-Object {
    Write-Host "process $($_.ProcessId) $($_.CommandLine.Substring(0, [Math]::Min(150, $_.CommandLine.Length)))"
    Get-NetTCPConnection -OwningProcess $_.ProcessId -ErrorAction SilentlyContinue |
      ForEach-Object { Write-Host "   $($_.State) $($_.RemoteAddress):$($_.RemotePort)" }
  }
  Get-ChildItem "$env:APPDATA\discord\logs" -Recurse -Filter *.log -ErrorAction SilentlyContinue |
    Where-Object { $_.LastWriteTime -gt $script:started } | ForEach-Object {
      Write-Host "--- $($_.FullName)"
      Get-Content $_.FullName -Tail 25 -ErrorAction SilentlyContinue | ForEach-Object { Write-Host "   $($_.Substring(0, [Math]::Min(400, $_.Length)))" }
    }
}

$setup = "$env:RUNNER_TEMP\DiscordSetup.exe"
curl.exe -fsSL -o $setup 'https://discord.com/api/downloads/distributions/app/installers/latest?channel=stable&platform=win&arch=x64'
$signature = Get-AuthenticodeSignature $setup
Write-Host "setup $((Get-Item $setup).Length) bytes, $($signature.Status), $($signature.SignerCertificate.Subject)"
if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Subject -notmatch 'Discord') { throw 'unexpected signer' }

Start-Process $setup # as a user would: a silent install (-s) leaves Discord unable to update
$log = "$env:APPDATA\discord\logs\renderer_js.log"
function Get-Splash { @(Get-Content $log -ErrorAction SilentlyContinue | Select-String 'onStateUpdate: (.*)$' | ForEach-Object { $_.Matches[0].Groups[1].Value }) }

# Discord is used once without the block. Closing it earlier would leave it half installed.
foreach ($i in 1..90) { if ((Get-Splash) -match 'launching') { break }; Start-Sleep 1 }
Write-Host "without the block, after $i s: $(Get-Splash | Select-Object -Last 1)"
Save-Screen '0-without-block'
if (-not ((Get-Splash) -match 'launching')) { Show-State 'without-block'; throw 'Discord does not start even without the block' }
Start-Sleep 5
Stop-Discord
Block-Direct
$unblocked = (Get-Splash).Count

# 1. Proxy settings alone, as in version 0.3.0.
$engine = Start-Process "$PWD\probe\cmd\discorddpi\assets\ciadpi.exe" -ArgumentList '-i 127.0.0.1 -p 18080 -G --tlsrec 1+s' -PassThru -WindowStyle Hidden
$env:HTTP_PROXY = $env:HTTPS_PROXY = 'http://127.0.0.1:18080'
$script:started = Get-Date
Start-Process "$root\Update.exe" -ArgumentList '--processStart Discord.exe --process-start-args --proxy-server=http://127.0.0.1:18080'
Start-Sleep 15
Save-Screen '1-proxy-settings-only'
$before = Get-Splash
$failing = $before | Select-Object -Skip $unblocked
Write-Host "proxy settings only: $($failing | Select-Object -Last 3)"
if (($failing -match 'launching') -or -not ($failing -match 'update-failure')) { throw 'the block does not stop the updater, so this test proves nothing' }
Stop-Discord
Stop-Process $engine -Force
Remove-Item Env:HTTP_PROXY, Env:HTTPS_PROXY

# 2. The app.
Add-Type @"
using System; using System.Runtime.InteropServices; using System.Text;
public static class Win {
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern IntPtr FindWindow(string c, string t);
  [DllImport("user32.dll")] public static extern IntPtr GetDlgItem(IntPtr w, int id);
  [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr w, uint m, IntPtr a, IntPtr b);
  [DllImport("user32.dll", CharSet=CharSet.Unicode)] public static extern int GetWindowText(IntPtr w, StringBuilder s, int n);
  public static string Text(IntPtr w) { var s = new StringBuilder(200); GetWindowText(w, s, 200); return s.ToString(); }
}
"@
$hosts = "$env:SystemRoot\System32\drivers\etc\hosts"
$original = [IO.File]::ReadAllText($hosts)
$script:started = Get-Date
$app = Start-Process "$PWD\build\DiscordDPI.exe" -PassThru
Start-Sleep 2
$button = [Win]::GetDlgItem([Win]::FindWindow('DiscordDPIWindow', 'DiscordDPI'), 1)
[Win]::PostMessage([Win]::FindWindow('DiscordDPIWindow', 'DiscordDPI'), 0x0111, [IntPtr]1, $button) | Out-Null
$passed = $false
foreach ($i in 1..60) {
  Start-Sleep 1
  $new = Get-Splash | Select-Object -Skip $before.Count
  if ($new -match 'launching') { $passed = $true; break }
}
Write-Host "button: $([Win]::Text($button))"
Write-Host "with the app, after $i s:"; $new | Select-Object -Unique | Select-Object -Last 25 | ForEach-Object { Write-Host "   $_" }
Save-Screen '2-app-splash'
Start-Sleep 25
Show-State '3-app'
$report = Get-Content "$env:LOCALAPPDATA\DiscordDPI\durum.txt" -Encoding utf8
$report | Write-Host
if (-not ($report -match '^discord\.com: \d+ \S+, [1-9]')) { throw 'Discord itself got no answer through the app' }
Write-Host "hosts:`n$([IO.File]::ReadAllText($hosts).Substring($original.Length))"
$code = curl.exe -s -o NUL -r 0-0 -w '%{http_code} from %{remote_ip}' https://stable.dl2.discordapp.net/distro/app/stable/win/x64/1.0.9275/full.distro
Write-Host "download host: $code"
if ($code -ne '206 from 127.68.80.73') { throw 'updates cannot be downloaded' }
if (-not $passed) { throw 'Discord did not get past its updater' }

# 3. A killed app leaves nothing behind.
$app.Kill(); Start-Sleep 4
if ([IO.File]::ReadAllText($hosts) -ne $original) { throw 'hosts lines stayed' }
Write-Host 'ok: hosts file is as before'
Stop-Discord
