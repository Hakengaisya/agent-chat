param(
    [string]$OutDir = "dist",
    [switch]$SkipWebBuild,
    [switch]$AllowDirty
)

$ErrorActionPreference = "Stop"
$RepoRoot = Split-Path -Parent $PSScriptRoot
$ResolvedOutDir = if ([System.IO.Path]::IsPathRooted($OutDir)) {
    [System.IO.Path]::GetFullPath($OutDir)
} else {
    [System.IO.Path]::GetFullPath((Join-Path $RepoRoot $OutDir))
}
$ReleaseDir = Join-Path $ResolvedOutDir "release"
$MaxSetupBytes = 256L * 1024L * 1024L

function Write-GZipFile {
    param(
        [string]$SourcePath,
        [string]$DestinationPath
    )
    $inputStream = [System.IO.File]::OpenRead($SourcePath)
    try {
        $outputStream = [System.IO.File]::Create($DestinationPath)
        try {
            $gzip = New-Object System.IO.Compression.GZipStream($outputStream, [System.IO.Compression.CompressionLevel]::Optimal)
            try {
                $inputStream.CopyTo($gzip)
            } finally {
                $gzip.Dispose()
            }
        } finally {
            $outputStream.Dispose()
        }
    } finally {
        $inputStream.Dispose()
    }
}

function Get-FileManifestEntry {
    param(
        [string]$Name,
        [string]$FullPath
    )
    $item = Get-Item -LiteralPath $FullPath
    $hash = (Get-FileHash -LiteralPath $FullPath -Algorithm SHA256).Hash.ToLowerInvariant()
    return [ordered]@{
        name   = $Name
        size   = [int64]$item.Length
        sha256 = $hash
    }
}

New-Item -ItemType Directory -Path $ResolvedOutDir -Force | Out-Null

if (-not $SkipWebBuild) {
    Write-Host "==> Building Web UI..." -ForegroundColor Cyan
    Push-Location (Join-Path $RepoRoot "web")
    try {
        if (-not (Test-Path "node_modules")) {
            npm ci --no-audit --no-fund
            if ($LASTEXITCODE -ne 0) { throw "npm ci failed with exit code $LASTEXITCODE" }
        }
        npm run build
        if ($LASTEXITCODE -ne 0) { throw "npm run build failed with exit code $LASTEXITCODE" }
    } finally {
        Pop-Location
    }
}

$exePath = Join-Path $ResolvedOutDir "agent-chat.exe"
$prevCgo = $env:CGO_ENABLED
Write-Host "==> Building agent-chat.exe (CGO_ENABLED=0)..." -ForegroundColor Cyan
Push-Location $RepoRoot
try {
    $env:CGO_ENABLED = "0"
    go build -trimpath -ldflags="-s -w" -o $exePath ./cmd/agent-chat
    if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }
} finally {
    $env:CGO_ENABLED = $prevCgo
    Pop-Location
}

foreach ($doc in @("LICENSE", "NOTICE")) {
    Copy-Item -LiteralPath (Join-Path $RepoRoot $doc) -Destination (Join-Path $ResolvedOutDir $doc) -Force
}

Write-Host "==> Generating Windows icon and logo assets..." -ForegroundColor Cyan
$svgPath = Join-Path $RepoRoot "web\public\favicon.svg"
$iconScript = Join-Path $RepoRoot "scripts\windows\icon.ts"
node $iconScript $svgPath $ResolvedOutDir
if ($LASTEXITCODE -ne 0) { throw "icon.ts failed with exit code $LASTEXITCODE" }

$icoPath = Join-Path $ResolvedOutDir "agent-chat.ico"
$logoPath = Join-Path $ResolvedOutDir "setup-logo.png"
if (-not (Test-Path -LiteralPath $icoPath) -or -not (Test-Path -LiteralPath $logoPath)) {
    throw "Icon generation did not produce agent-chat.ico and setup-logo.png"
}

$csc = Join-Path $env:SystemRoot "Microsoft.NET\Framework64\v4.0.30319\csc.exe"
if (-not (Test-Path -LiteralPath $csc)) {
    throw "Missing .NET Framework 4.0 x64 compiler at $csc"
}

$setupSrc = Join-Path $RepoRoot "scripts\windows\Setup.cs"
$setupOut = Join-Path $ResolvedOutDir "AgentChat-Setup.exe"
$payloadDir = Join-Path $ResolvedOutDir (".setup-payload-" + [Guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $payloadDir -Force | Out-Null
try {
    Write-Host "==> Compressing bundle payloads and compiling AgentChat-Setup.exe..." -ForegroundColor Cyan
    $bundleFiles = @("agent-chat.exe", "LICENSE", "NOTICE")
    $resourceArgs = @()
    for ($i = 0; $i -lt $bundleFiles.Count; $i++) {
        $src = Join-Path $ResolvedOutDir $bundleFiles[$i]
        $gz = Join-Path $payloadDir ("payload-" + $i + ".gz")
        Write-GZipFile -SourcePath $src -DestinationPath $gz
        $resourceArgs += "/resource:$gz,bundle$i"
    }
    $cscArgs = @(
        "/nologo",
        "/target:winexe",
        "/win32icon:$icoPath",
        "/resource:$icoPath,brand.ico",
        "/resource:$logoPath,brand.png",
        "/platform:x64",
        "/optimize+",
        "/reference:System.Windows.Forms.dll",
        "/reference:System.Drawing.dll",
        "/reference:System.Web.Extensions.dll",
        "/out:$setupOut"
    ) + $resourceArgs + @($setupSrc)
    & $csc @cscArgs
    if ($LASTEXITCODE -ne 0) { throw "csc.exe failed with exit code $LASTEXITCODE" }
} finally {
    if (Test-Path -LiteralPath $payloadDir) {
        Remove-Item -LiteralPath $payloadDir -Recurse -Force
    }
}

$setupSize = (Get-Item -LiteralPath $setupOut).Length
if ($setupSize -le 0 -or $setupSize -gt $MaxSetupBytes) {
    throw "AgentChat-Setup.exe size $setupSize is outside the allowed 1..$MaxSetupBytes byte range"
}

Write-Host "==> Reading version metadata and packaging release artifacts..." -ForegroundColor Cyan
$versionOutput = & $exePath version --json
if ($LASTEXITCODE -ne 0) { throw "agent-chat.exe version --json failed with exit code $LASTEXITCODE" }
$versionJson = $versionOutput -join "`n"
if ((Get-Command ConvertFrom-Json).Parameters.ContainsKey("DateKind")) {
    $build = $versionJson | ConvertFrom-Json -DateKind String
} else {
    $build = $versionJson | ConvertFrom-Json
}
$builtAt = if ($build.built_at -is [DateTime] -or $build.built_at -is [DateTimeOffset]) {
    $build.built_at.ToUniversalTime().ToString("yyyy-MM-ddTHH:mm:ssZ", [System.Globalization.CultureInfo]::InvariantCulture)
} else {
    [string]$build.built_at
}
if ([string]::IsNullOrWhiteSpace($build.version) -or
    [string]::IsNullOrWhiteSpace($build.commit) -or
    [string]::IsNullOrWhiteSpace($builtAt) -or
    ($build.build_id -notmatch '^[a-f0-9]{64}$')) {
    throw "agent-chat.exe version --json returned incomplete or invalid metadata"
}
if (($build.modified -eq $true) -and (-not $AllowDirty)) {
    throw "Release only a build of a committed, unmodified tree (use -AllowDirty for local packaging)."
}

if (Test-Path -LiteralPath $ReleaseDir) {
    Remove-Item -LiteralPath $ReleaseDir -Recurse -Force
}
New-Item -ItemType Directory -Path $ReleaseDir -Force | Out-Null

$archiveName = "agent-chat-windows-x64.zip"
$archivePath = Join-Path $ReleaseDir $archiveName
$packageFiles = @("agent-chat.exe", "LICENSE", "NOTICE")

Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.IO.Compression.FileSystem
$zip = [System.IO.Compression.ZipFile]::Open($archivePath, [System.IO.Compression.ZipArchiveMode]::Create)
try {
    foreach ($name in $packageFiles) {
        $src = Join-Path $ResolvedOutDir $name
        [void][System.IO.Compression.ZipFileExtensions]::CreateEntryFromFile(
            $zip,
            $src,
            $name,
            [System.IO.Compression.CompressionLevel]::Optimal
        )
    }
} finally {
    $zip.Dispose()
}

$releaseSetupPath = Join-Path $ReleaseDir "AgentChat-Setup.exe"
Copy-Item -LiteralPath $setupOut -Destination $releaseSetupPath -Force

$fileEntries = @()
foreach ($name in $packageFiles) {
    $fileEntries += Get-FileManifestEntry -Name $name -FullPath (Join-Path $ResolvedOutDir $name)
}

$manifest = [ordered]@{
    schema   = 1
    platform = "windows-x64"
    version  = [string]$build.version
    commit   = [string]$build.commit
    built_at = $builtAt
    build_id = [string]$build.build_id
    archive  = Get-FileManifestEntry -Name $archiveName -FullPath $archivePath
    files    = $fileEntries
}

$manifestPath = Join-Path $ReleaseDir "manifest.json"
$manifestJson = ($manifest | ConvertTo-Json -Depth 5) + "`n"
[System.IO.File]::WriteAllText($manifestPath, $manifestJson, (New-Object System.Text.UTF8Encoding($false)))

Write-Host "==> Verifying AgentChat-Setup.exe embedded bundle..." -ForegroundColor Cyan
$verifyProc = Start-Process -FilePath $releaseSetupPath -ArgumentList "--verify-bundle" -Wait -PassThru -NoNewWindow
if ($verifyProc.ExitCode -ne 0) {
    throw "AgentChat-Setup.exe --verify-bundle failed with exit code $($verifyProc.ExitCode)"
}

Write-Host "==> Release artifacts ready in $ReleaseDir" -ForegroundColor Green
