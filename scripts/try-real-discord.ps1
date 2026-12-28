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
    Write-Host "process $($_.ProcessId) $($_.CommandLine)"
    Get-NetTCPConnection -OwningProcess $_.ProcessId -ErrorAction SilentlyContinue |
      ForEach-Object { Write-Host "   $($_.State) $($_.RemoteAddress):$($_.RemotePort)" }
  }
  Get-ChildItem $root, "$env:APPDATA\discord" -Recurse -Filter *.log -ErrorAction SilentlyContinue |
    Where-Object { $_.LastWriteTime -gt $script:started } | ForEach-Object {
      Write-Host "--- $($_.FullName)"
      Get-Content $_.FullName -Tail 40 -ErrorAction SilentlyContinue | ForEach-Object { Write-Host "   $($_.Substring(0, [Math]::Min(400, $_.Length)))" }
    }
}

$setup = "$env:RUNNER_TEMP\DiscordSetup.exe"
curl.exe -fsSL -o $setup 'https://discord.com/api/downloads/distributions/app/installers/latest?channel=stable&platform=win&arch=x64'
$signature = Get-AuthenticodeSignature $setup
Write-Host "setup $((Get-Item $setup).Length) bytes, $($signature.Status), $($signature.SignerCertificate.Subject)"
if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Subject -notmatch 'Discord') { throw 'unexpected signer' }

$script:started = Get-Date
Start-Process $setup -ArgumentList '-s'
foreach ($i in 1..60) { if (Get-ChildItem "$root\app-*\Discord.exe" -ErrorAction SilentlyContinue) { break }; Start-Sleep 2 }
Start-Sleep 45
Show-State '0-installed'
Get-ChildItem $root -Depth 1 | ForEach-Object { Write-Host "$($_.FullName.Substring($root.Length)) $($_.Length)" }
Stop-Discord
Block-Direct

$engine = Start-Process "$PWD\probe\cmd\discorddpi\assets\ciadpi.exe" -ArgumentList '-i 127.0.0.1 -p 18080 -G --tlsrec 1+s' -PassThru -WindowStyle Hidden
$env:HTTP_PROXY = $env:HTTPS_PROXY = 'http://127.0.0.1:18080'
$script:started = Get-Date
$program = if (Test-Path "$root\Update.exe") { "$root\Update.exe" } else { (Get-ChildItem "$root\app-*\Discord.exe")[-1].FullName }
Write-Host "starting $program"
$arguments = '--proxy-server=http://127.0.0.1:18080'
if ($program -like '*Update.exe') { $arguments = "--processStart Discord.exe --process-start-args $arguments" }
Start-Process $program -ArgumentList $arguments
Start-Sleep 60
Show-State '1-like-0.3.0'
Stop-Discord
Stop-Process $engine -Force
