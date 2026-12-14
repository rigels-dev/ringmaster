# Install Ringmaster on Windows (experimental; WSL 2 with install.sh is the
# recommended route).
#
#   irm https://raw.githubusercontent.com/rigels-dev/ringmaster/main/install.ps1 | iex
#
# Environment:
#   RINGMASTER_VERSION   release to install, e.g. v0.2.0-bellatrix (default: latest)
#   RINGMASTER_HOME      install directory (default: %LOCALAPPDATA%\Programs\ringmaster)
#   RINGMASTER_ARCHIVE   install from a local release .zip instead of downloading
#   RINGMASTER_BASE_URL  download from a mirror laid out like GitHub releases
#
# The install's bin folder is added to your user PATH; run the script again to upgrade.

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue' # Invoke-WebRequest is far slower with a progress bar

$Repo = 'rigels-dev/ringmaster'

function Fail([string]$Message) {
    Write-Host "ringmaster install: $Message" -ForegroundColor Red
    throw "ringmaster install failed"
}

$HomeDir = if ($env:RINGMASTER_HOME) { $env:RINGMASTER_HOME } else { Join-Path $env:LOCALAPPDATA 'Programs\ringmaster' }

# The OS's own architecture: a 32-bit or emulated PowerShell reports its own in PROCESSOR_ARCHITECTURE
$cpu = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
switch ($cpu) {
    'AMD64' { $arch = 'amd64' }
    'ARM64' { $arch = 'arm64' }
    default { Fail "unsupported CPU $cpu" }
}

$tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("ringmaster-" + [System.Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $tmp | Out-Null

try {
    if ($env:RINGMASTER_ARCHIVE) {
        $archive = $env:RINGMASTER_ARCHIVE
        if (-not (Test-Path -LiteralPath $archive -PathType Leaf)) { Fail "no such archive: $archive" }
    } else {
        $version = $env:RINGMASTER_VERSION
        if (-not $version) {
            $latest = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repo/releases/latest" -Headers @{ 'User-Agent' = 'ringmaster-install' }
            $version = $latest.tag_name
            if (-not $version) { Fail 'could not find the latest release' }
        }
        $name = "ringmaster-$version-windows-$arch.zip"
        $base = if ($env:RINGMASTER_BASE_URL) { $env:RINGMASTER_BASE_URL } else { "https://github.com/$Repo/releases/download" }
        $base = "$base/$version"
        Write-Host "Downloading Ringmaster $version for windows/$arch..."
        $archive = Join-Path $tmp $name
        try { Invoke-WebRequest -Uri "$base/$name" -OutFile $archive -UseBasicParsing }
        catch { Fail "download failed: $base/$name" }
        $sumsFile = Join-Path $tmp 'checksums.txt'
        try { Invoke-WebRequest -Uri "$base/ringmaster-$version-checksums.txt" -OutFile $sumsFile -UseBasicParsing }
        catch { Fail 'could not download checksums' }

        $expected = $null
        foreach ($line in Get-Content -LiteralPath $sumsFile) {
            $parts = $line -split '\s+', 2
            if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $name) { $expected = $parts[0].ToLower() }
        }
        if (-not $expected) { Fail "no checksum listed for $name" }
        $actual = (Get-FileHash -LiteralPath $archive -Algorithm SHA256).Hash.ToLower()
        if ($actual -ne $expected) { Fail "checksum mismatch for $name; not installing" }
    }

    # Unpack next to the current install, then swap it in
    $unpack = Join-Path $tmp 'unpack'
    Expand-Archive -LiteralPath $archive -DestinationPath $unpack -Force
    $src = Get-ChildItem -LiteralPath $unpack -Directory | Select-Object -First 1
    if (-not $src -or -not (Test-Path -LiteralPath (Join-Path $src.FullName 'bin\ringmaster.exe'))) {
        Fail 'archive does not contain bin\ringmaster.exe'
    }

    $parent = Split-Path -Parent $HomeDir
    if (-not (Test-Path -LiteralPath $parent)) { New-Item -ItemType Directory -Path $parent | Out-Null }
    $staged = "$HomeDir.new"
    if (Test-Path -LiteralPath $staged) { Remove-Item -LiteralPath $staged -Recurse -Force }
    Copy-Item -LiteralPath $src.FullName -Destination $staged -Recurse
    if (Test-Path -LiteralPath $HomeDir) {
        try { Remove-Item -LiteralPath $HomeDir -Recurse -Force }
        catch { Fail "could not replace $HomeDir; close any running ringmaster and try again" }
    }
    Move-Item -LiteralPath $staged -Destination $HomeDir
} finally {
    Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
}

$binDir = Join-Path $HomeDir 'bin'
$exe = Join-Path $binDir 'ringmaster.exe'
Write-Host "Installed $(& $exe --version) to $HomeDir"

# Put bin on the user PATH, for new terminals and for this one
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
$entries = @($userPath -split ';' | Where-Object { $_ })
if ($entries -notcontains $binDir) {
    [Environment]::SetEnvironmentVariable('Path', (($entries + $binDir) -join ';'), 'User')
    Write-Host "Added $binDir to your user PATH (open a new terminal to use it)."
}
if (($env:Path -split ';') -notcontains $binDir) { $env:Path = "$env:Path;$binDir" }

# What the tool needs at run time
if (-not (Get-Command git -ErrorAction SilentlyContinue)) {
    Write-Host 'Note: git 2.38 or newer is required (https://git-scm.com/download/win).'
}
$node = Get-Command node -ErrorAction SilentlyContinue
if ($node) {
    $major = [int](((& node --version) -replace '^v', '') -split '\.')[0]
    if ($major -lt 22) { Write-Host "Note: the web UI needs Node.js 22 or newer (found $(& node --version))." }
} else {
    Write-Host 'Note: the web UI needs Node.js 22 or newer; the CLI works without it.'
}
Write-Host 'Windows support is experimental; WSL 2 is the recommended way to run Ringmaster on Windows.'
Write-Host 'Next: ringmaster config   (set up providers and agents)'
