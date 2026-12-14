[CmdletBinding()]
param(
    [Parameter(Mandatory = $true, Position = 0)]
    [ValidateSet('start', 'stop', 'status', 'connect')]
    [string]$Action,

    [Parameter(Mandatory = $true, Position = 1)]
    [string]$SourcePath
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 2.0

if (-not $env:LOCALAPPDATA) {
    throw 'LOCALAPPDATA is unavailable; cannot stage the native Windows Assistant Bridge.'
}

$installDir = Join-Path $env:LOCALAPPDATA 'LazyMind\assistant-bridge'
$receiptPath = Join-Path $installDir 'launcher-path.txt'
$installedBinary = Join-Path $installDir 'lazymind.exe'
if (Test-Path -LiteralPath $receiptPath -PathType Leaf) {
    $installedBinary = (Get-Content -LiteralPath $receiptPath -Raw).Trim()
    if (-not $installedBinary.StartsWith($installDir + [IO.Path]::DirectorySeparatorChar, [StringComparison]::OrdinalIgnoreCase)) { throw 'Invalid Assistant Bridge launcher receipt.' }
}
$bridgePort = if ($env:LAZYMIND_WSL_BRIDGE_PORT) { $env:LAZYMIND_WSL_BRIDGE_PORT } else { '8090' }
if ($bridgePort -notmatch '^\d{1,5}$' -or [int]$bridgePort -lt 1 -or [int]$bridgePort -gt 65535) { throw 'Invalid LazyMind frontend port.' }
$deployment = if ($env:LAZYMIND_WSL_BRIDGE_DEPLOYMENT) { $env:LAZYMIND_WSL_BRIDGE_DEPLOYMENT } else { 'compose' }
if ($deployment -notin @('local', 'compose')) { throw 'Invalid LazyMind deployment type.' }
$env:LAZYMIND_RUNTIME_PROFILE = "${deployment}-bridge"
$env:LAZYMIND_ASSISTANT_ORIGIN = "http://localhost:$bridgePort"
$clientArguments = @('--client-id', "$deployment`:$SourcePath`:$bridgePort", '--server-url', $env:LAZYMIND_ASSISTANT_ORIGIN)

function Invoke-Bridge([string]$Path, [string[]]$Arguments) {
    $output = & $Path @Arguments
    if ($LASTEXITCODE -ne 0) {
        throw "Assistant Bridge command failed with exit code $LASTEXITCODE"
    }
    return ($output -join [Environment]::NewLine)
}

function Get-TextDigest([string]$Text) {
    $hasher = [Security.Cryptography.SHA256]::Create()
    try {
        $hash = $hasher.ComputeHash([Text.Encoding]::UTF8.GetBytes($Text))
        return [BitConverter]::ToString($hash).Replace('-', '').ToLowerInvariant()
    } finally {
        $hasher.Dispose()
    }
}

# WSL environment paths are not valid Windows runtime roots. The native
# process must resolve its home and data paths from the active Windows user.
Remove-Item Env:LAZYMIND_HOME -ErrorAction SilentlyContinue
Remove-Item Env:LAZYMIND_LOCAL_BUILD_ROOT -ErrorAction SilentlyContinue

if ($Action -ne 'start') {
    $binary = if (Test-Path -LiteralPath $installedBinary -PathType Leaf) {
        $installedBinary
    } elseif (Test-Path -LiteralPath $SourcePath -PathType Leaf) {
        $SourcePath
    } else {
        $null
    }
    switch ($Action) {
        'stop' {
            if ($binary) { Invoke-Bridge $binary (@('assistant', 'stop') + $clientArguments) | Out-Null }
        }
        'status' {
            if (-not $binary) { throw 'Native Windows Assistant Bridge launcher was not found.' }
            Invoke-Bridge $binary (@('assistant', 'status') + $clientArguments)
        }
        'connect' {
            if (-not $binary) { throw 'Native Windows Assistant Bridge launcher was not found.' }
            Invoke-Bridge $binary @('internal', 'agent', 'codex', 'connect')
        }
    }
    Write-Output "LAZYMIND_ASSISTANT_BRIDGE_OK:$Action"
    return
}

if (-not (Test-Path -LiteralPath $SourcePath -PathType Leaf)) {
    throw "Windows Assistant Bridge build was not found: $SourcePath"
}

# Never replace an in-use executable or stop another deployment's bridge.
# The CLI stages the developer daemon independently of this launcher.
$digest = (Get-FileHash -LiteralPath $SourcePath -Algorithm SHA256).Hash.ToLowerInvariant()
$sidecar = Join-Path (Split-Path -Parent $SourcePath) 'workflow-connectors'
$hasSidecar = Test-Path -LiteralPath $sidecar -PathType Container
$sidecarHosts = @()
if ($hasSidecar) {
    $identity = @($digest)
    $desktopSidecars = (Test-Path -LiteralPath (Join-Path $sidecar 'codex')) -or (Test-Path -LiteralPath (Join-Path $sidecar 'workbuddy'))
    $dshSidecar = Test-Path -LiteralPath (Join-Path $sidecar 'dsh')
    foreach ($connectorHost in @('codex', 'workbuddy', 'dsh')) {
        if (($connectorHost -eq 'dsh' -and -not $dshSidecar) -or ($connectorHost -ne 'dsh' -and $dshSidecar -and -not $desktopSidecars)) { continue }
        $hostPath = Join-Path $sidecar $connectorHost
        try {
            $manifest = Join-Path $hostPath 'connector.json'
            if (-not (Test-Path -LiteralPath $manifest -PathType Leaf)) {
                throw "Missing installation record: $manifest"
            }
            # Include module contents so a damaged or repaired host gets its
            # own launcher directory even when the manifest is unchanged.
            $directory = Get-Item -LiteralPath $hostPath
            $files = Get-ChildItem -LiteralPath $directory.FullName -File -Recurse -Force | Sort-Object FullName
            $fingerprint = foreach ($file in $files) {
                $relative = $file.FullName.Substring($directory.FullName.Length + 1)
                $fileDigest = (Get-FileHash -LiteralPath $file.FullName -Algorithm SHA256).Hash
                "$relative=$fileDigest"
            }
            $hostDigest = Get-TextDigest ($fingerprint -join "`n")
            $identity += "$connectorHost=$hostDigest"
            $sidecarHosts += $connectorHost
        } catch {
            [Console]::Error.WriteLine("Workflow Connector source package ($connectorHost) ${hostPath}: $($_.Exception.Message)")
        }
    }
    if ($sidecarHosts.Count -eq 0) { $identity += 'invalid-connectors' }
    # A fixed-length staging key keeps additional connectors from growing the
    # launcher path past the legacy Windows PowerShell path limit.
    $digest = Get-TextDigest ($identity -join "`n")
}
$versionDirectory = Join-Path $installDir $digest
$installedBinary = Join-Path $versionDirectory 'lazymind.exe'
New-Item -ItemType Directory -Force -Path $versionDirectory | Out-Null
$temporary = "$installedBinary.$PID.tmp"
try {
    if (-not (Test-Path -LiteralPath $installedBinary -PathType Leaf)) {
        Copy-Item -LiteralPath $SourcePath -Destination $temporary -Force
        Move-Item -LiteralPath $temporary -Destination $installedBinary -Force
    }
} finally {
    Remove-Item -LiteralPath $temporary -Force -ErrorAction SilentlyContinue
}
if ($hasSidecar) {
    $installedSidecar = Join-Path $versionDirectory 'workflow-connectors'
    New-Item -ItemType Directory -Force -Path $installedSidecar | Out-Null
}
foreach ($connectorHost in $sidecarHosts) {
    $hostPath = Join-Path $sidecar $connectorHost
    $installedHost = Join-Path $installedSidecar $connectorHost
    if (Test-Path -LiteralPath $installedHost -PathType Container) { continue }
    $temporaryHost = "$installedHost.$PID.tmp"
    try {
        Copy-Item -LiteralPath $hostPath -Destination $temporaryHost -Recurse
        [IO.Directory]::Move($temporaryHost, $installedHost)
    } catch {
        if (-not (Test-Path -LiteralPath $installedHost -PathType Container)) {
            [Console]::Error.WriteLine("Workflow Connector staged package ($connectorHost) ${installedHost}: $($_.Exception.Message)")
        }
    } finally {
        Remove-Item -LiteralPath $temporaryHost -Recurse -Force -ErrorAction SilentlyContinue
    }
}
Set-Content -LiteralPath $receiptPath -Value $installedBinary -Encoding UTF8
Invoke-Bridge $installedBinary (@('assistant', 'start') + $clientArguments) | Out-Null
$status = Invoke-Bridge $installedBinary (@('assistant', 'status') + $clientArguments) | ConvertFrom-Json
if ($status.running -isnot [bool] -or -not $status.running -or $status.platform -ne 'windows') {
    throw 'Native Windows Assistant Bridge health verification failed.'
}
Write-Output 'LAZYMIND_ASSISTANT_BRIDGE_OK:start'
