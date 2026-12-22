[CmdletBinding()]
param(
    [Parameter(Position = 0)]
    [ValidateSet('build', 'installer', 'stage-policy-installer', 'pack-policy-installer', 'resume', 'resume-installer', 'doctor', 'clean', 'clean-all')]
    [string]$Action = 'build',
    [string]$Prepackaged
)

$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 2.0

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..')).Path
$targetRoot = Join-Path $repoRoot 'desktop\build\windows-x64'
$runtimeRoot = Join-Path $targetRoot 'runtime'
$distRoot = Join-Path $repoRoot 'desktop\dist'
$electronRoot = Join-Path $repoRoot 'desktop\electron'
$installerResourcesRoot = Join-Path $targetRoot 'installer-resources'
$desktopLauncherPath = Join-Path $targetRoot 'lazymind-desktop-launcher.exe'
$pythonVersion = '3.11.15'
$goBuildArgs = @('-trimpath', '-buildvcs=false', '-ldflags=-s -w')

function Assert-PathUnderRepo([string]$Path) {
    $repoPrefix = [IO.Path]::GetFullPath($repoRoot).TrimEnd('\') + '\'
    $resolved = [IO.Path]::GetFullPath($Path)
    if (-not $resolved.StartsWith($repoPrefix, [StringComparison]::OrdinalIgnoreCase)) {
        throw "Refusing to modify path outside repository: $resolved"
    }
}

function Remove-GeneratedPath([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path)) { return }
    Assert-PathUnderRepo $Path
    Remove-Item -LiteralPath $Path -Recurse -Force
}

function Remove-DistArtifacts([string]$Pattern) {
    if (-not (Test-Path -LiteralPath $distRoot -PathType Container)) { return }
    Get-ChildItem -LiteralPath $distRoot -File -Filter $Pattern -ErrorAction SilentlyContinue |
        ForEach-Object { Remove-GeneratedPath $_.FullName }
}

function New-WindowsZipFileName {
    $commit = (& git.exe -C $repoRoot rev-parse --short=8 HEAD).Trim()
    if ($LASTEXITCODE -ne 0 -or $commit -notmatch '^[0-9a-fA-F]{7,}$') {
        throw 'Could not resolve the Git commit for the Windows Desktop artifact name.'
    }
    $timestamp = (Get-Date).ToString('yyyyMMdd-HHmmss', [Globalization.CultureInfo]::InvariantCulture)
    return "LazyMind-windows-x64-$timestamp-$commit.zip"
}

function New-WindowsInstallerFileName {
    $commit = (& git.exe -C $repoRoot rev-parse --short=8 HEAD).Trim()
    if ($LASTEXITCODE -ne 0 -or $commit -notmatch '^[0-9a-fA-F]{7,}$') {
        throw 'Could not resolve the Git commit for the Windows Desktop installer name.'
    }
    $package = Get-Content -LiteralPath (Join-Path $electronRoot 'package.json') -Raw | ConvertFrom-Json
    if ([string]$package.version -notmatch '^\d+\.\d+\.\d+(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$') {
        throw 'Windows installer package version must use SemVer.'
    }
    $timestamp = (Get-Date).ToString('yyyyMMdd-HHmmss', [Globalization.CultureInfo]::InvariantCulture)
    return "LazyMind-windows-x64-installer-$($package.version)-$timestamp-$commit.exe"
}

function Import-EnvFile([string]$Path) {
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { return }
    foreach ($line in Get-Content -LiteralPath $Path) {
        $text = $line.Trim()
        if (-not $text -or $text.StartsWith('#')) { continue }
        if ($text.StartsWith('export ')) { $text = $text.Substring(7).Trim() }
        $separator = $text.IndexOf('=')
        if ($separator -le 0) { continue }
        $name = $text.Substring(0, $separator).Trim()
        if ($name -notmatch '^[A-Za-z_][A-Za-z0-9_]*$') { continue }
        if ([Environment]::GetEnvironmentVariable($name, 'Process')) { continue }
        $value = $text.Substring($separator + 1).Trim()
        if ($value.Length -ge 2 -and (($value[0] -eq '"' -and $value[$value.Length - 1] -eq '"') -or ($value[0] -eq "'" -and $value[$value.Length - 1] -eq "'"))) {
            $value = $value.Substring(1, $value.Length - 2)
        }
        $value = $value.Replace('$(HOME)', $HOME).Replace('$(CURDIR)', $repoRoot)
        [Environment]::SetEnvironmentVariable($name, $value, 'Process')
    }
}

function Initialize-Environment {
    $profile = $env:MIRROR_PROFILE
    if (-not $profile) { $profile = 'cn' }
    Import-EnvFile (Join-Path $repoRoot ".env.mirrors.$profile")
    Import-EnvFile (Join-Path $repoRoot '.env')
    Import-EnvFile (Join-Path $repoRoot 'local\config.env')
    Import-EnvFile (Join-Path $repoRoot 'local\config.win.env')
    $env:MIRROR_PROFILE = $profile
    $env:CGO_ENABLED = '0'
    $env:PYTHONDONTWRITEBYTECODE = '1'
    # Stable Windows packaging policy; old local config must not enable experimental modes.
    $env:LAZYMIND_DESKTOP_DEFER_HISTORY = 'true'
    $env:LAZYMIND_DESKTOP_DEFER_PYTHON = 'true'
    $env:LAZYMIND_DESKTOP_SHARE_PYTHON = 'false'
    $env:LAZYMIND_DESKTOP_PRUNE_PYTHON = 'true'
    $env:UV_PYTHON_INSTALL_DIR = Join-Path $runtimeRoot 'runtimes\python'
    $env:LAZYMIND_DESKTOP_RUNTIME_STAGE = $runtimeRoot
    $env:LAZYMIND_DESKTOP_OUTPUT_DIR = $distRoot
    $env:LAZYMIND_NSIS_CAPTURE_UNINSTALLER = '0'
    $env:LAZYMIND_DESKTOP_WINDOWS_ICON = Join-Path $targetRoot 'LazyMind.ico'
    $env:LAZYMIND_DESKTOP_WINDOWS_LAUNCHER = $desktopLauncherPath
    $env:LAZYMIND_DESKTOP_INSTALLER_RESOURCES = $installerResourcesRoot
    if (-not $env:ELECTRON_CACHE) {
        $env:ELECTRON_CACHE = Join-Path $repoRoot 'desktop\cache\electron'
    }
    if (-not $env:ELECTRON_BUILDER_CACHE) {
        $env:ELECTRON_BUILDER_CACHE = Join-Path $repoRoot 'desktop\cache\electron-builder'
    }
}

function Assert-Command([string]$Name, [string]$Hint) {
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "Missing required command '$Name'. $Hint"
    }
}

function Install-FeishuCLI {
    $release = Get-Content -Raw -LiteralPath (Join-Path $repoRoot 'backend/core/providerconnection/feishu-cli-release.json') | ConvertFrom-Json
    $version = $release.version
    $archiveSha256 = $release.archive_sha256.'windows-amd64'
    $licenseSha256 = $release.license_sha256
    Write-Host "==> Installing verified Feishu CLI $version"
    $archive = Join-Path $targetRoot "lark-cli-$version-windows-amd64.zip"
    $unpacked = Join-Path $targetRoot 'lark-cli-unpacked'
    Invoke-WebRequest -UseBasicParsing -Uri "https://github.com/larksuite/cli/releases/download/v$version/lark-cli-$version-windows-amd64.zip" -OutFile $archive
    $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $archive).Hash.ToLowerInvariant()
    if ($actual -ne $archiveSha256) {
        throw "Feishu CLI archive integrity mismatch"
    }
    Remove-GeneratedPath $unpacked
    Expand-Archive -LiteralPath $archive -DestinationPath $unpacked -Force
    $binary = Get-ChildItem -LiteralPath $unpacked -Filter 'lark-cli.exe' -File -Recurse | Select-Object -First 1
    if (-not $binary) {
        throw 'Official Feishu CLI archive did not contain lark-cli.exe'
    }
    $destination = Join-Path $runtimeRoot 'bin\lark-cli.exe'
    Copy-Item -LiteralPath $binary.FullName -Destination $destination -Force
    $binaryHash = (Get-FileHash -Algorithm SHA256 -LiteralPath $destination).Hash.ToLowerInvariant()
    Set-Content -LiteralPath (Join-Path $runtimeRoot 'bin\lark-cli.sha256') -Value $binaryHash -Encoding ascii
    $licenseDir = Join-Path $runtimeRoot 'licenses\lark-cli'
    New-Item -ItemType Directory -Force -Path $licenseDir | Out-Null
    $licensePath = Join-Path $licenseDir 'LICENSE'
    Invoke-WebRequest -UseBasicParsing -Uri "https://raw.githubusercontent.com/larksuite/cli/v$version/LICENSE" -OutFile $licensePath
    $actualLicense = (Get-FileHash -Algorithm SHA256 -LiteralPath $licensePath).Hash.ToLowerInvariant()
    if ($actualLicense -ne $licenseSha256) {
        throw 'Feishu CLI license integrity mismatch'
    }
}

function Invoke-Doctor {
    if ([Runtime.InteropServices.RuntimeInformation]::OSArchitecture -ne [Runtime.InteropServices.Architecture]::X64) {
        throw 'LazyMind Windows Desktop currently supports Windows x64 only.'
    }
    Assert-Command 'git.exe' 'Install Git for Windows.'
    Assert-Command 'go.exe' 'Install Go 1.27.3 or newer.'
    Assert-Command 'uv.exe' 'Install uv.'
    Assert-Command 'node.exe' 'Install Node.js 22.19 or newer.'
    Assert-Command 'pnpm.cmd' 'Install pnpm.'
    Write-Host 'Windows x64 Desktop build prerequisites are available (CGO is disabled).'
}

function Invoke-Native([string]$Command, [string[]]$Arguments, [string]$WorkingDirectory = $repoRoot) {
    Push-Location $WorkingDirectory
    try {
        & $Command @Arguments
        if ($LASTEXITCODE -ne 0) {
            throw "$Command exited with code $LASTEXITCODE"
        }
    } finally {
        Pop-Location
    }
}

function Invoke-NativeWithRetry(
    [string]$Operation,
    [string]$Command,
    [string[]]$Arguments,
    [string]$WorkingDirectory = $repoRoot,
    [int]$MaximumAttempts = 3
) {
    for ($attempt = 1; $attempt -le $MaximumAttempts; $attempt++) {
        try {
            Invoke-Native $Command $Arguments $WorkingDirectory
            return
        } catch {
            if ($attempt -eq $MaximumAttempts) {
                throw
            }
            $delaySeconds = 5 * $attempt
            Write-Warning "$Operation attempt $attempt/$MaximumAttempts failed: $($_.Exception.Message)"
            Write-Host "Retrying $Operation in $delaySeconds seconds."
            Start-Sleep -Seconds $delaySeconds
        }
    }
}

function Invoke-WindowsPackagingWithRetry([ValidateSet('zip', 'nsis', 'dir')][string]$Target, [string]$Prepackaged) {
    if ($Target -eq 'nsis') {
        Assert-WindowsGUISubsystem (Join-Path $env:LAZYMIND_DESKTOP_INSTALLER_RESOURCES 'lazymind-installer-maintenance.exe')
    }
    $maximumAttempts = 3
    for ($attempt = 1; $attempt -le $maximumAttempts; $attempt++) {
        try {
            # pnpm run sets npm_execpath to pnpm.cjs, which electron-builder 24's
            # native rebuilder tries to execute as a Windows binary. pnpm exec
            # launches the same CLI without that lifecycle-script environment.
            if ($Prepackaged) {
                # The per-user installer must not add resources/elevate.exe after manifest signing.
                Invoke-Native 'pnpm.cmd' @('exec', 'electron-builder', '--config', 'electron-builder.config.cjs', '-c.nsis.packElevateHelper=false', '--win', 'nsis', '--x64', '--prepackaged', $Prepackaged, '--publish', 'never') $electronRoot
            } elseif ($Target -eq 'dir') {
                Invoke-Native 'pnpm.cmd' @('exec', 'electron-builder', '--config', 'electron-builder.config.cjs', '--win', '--x64', '--dir', '--publish', 'never') $electronRoot
            } else {
                Invoke-Native 'pnpm.cmd' @('exec', 'electron-builder', '--config', 'electron-builder.config.cjs', '--win', $Target, '--x64', '--publish', 'never') $electronRoot
            }
            return
        } catch {
            if ($attempt -eq $maximumAttempts) {
                throw
            }
            $delaySeconds = 10 * $attempt
            Write-Warning "Windows packaging attempt $attempt/$maximumAttempts failed: $($_.Exception.Message)"
            Write-Host "Retrying Windows packaging in $delaySeconds seconds; completed Electron and builder downloads remain cached."
            if (-not $Prepackaged) {
                Remove-GeneratedPath (Join-Path $distRoot 'win-unpacked')
            }
            Remove-GeneratedPath (Join-Path $env:LAZYMIND_DESKTOP_OUTPUT_DIR 'LazyMind-windows-x64-installer.exe')
            if ($Prepackaged) {
                Remove-GeneratedPath (Join-Path $env:LAZYMIND_DESKTOP_OUTPUT_DIR 'embedded-uninstaller.exe')
            }
            Start-Sleep -Seconds $delaySeconds
        }
    }
}

function Build-GoBinary([string]$Directory, [string]$Output, [string[]]$Package = @('.'), [switch]$WindowsGUI, [string]$UpdateConfiguration) {
    New-Item -ItemType Directory -Force -Path (Split-Path $Output) | Out-Null
    $buildArgs = $goBuildArgs
    if ($WindowsGUI) {
        $buildArgs = @('-trimpath', '-buildvcs=false', '-ldflags=-s -w -H=windowsgui')
        if ($UpdateConfiguration) {
            $buildArgs[2] += " -X main.embeddedConfig=$UpdateConfiguration"
        }
    }
    Invoke-NativeWithRetry 'Go module download/build' 'go.exe' (@('build') + $buildArgs + @('-o', $Output) + $Package) $Directory
}

function Assert-WindowsGUISubsystem([string]$Path) {
    $bytes = [IO.File]::ReadAllBytes($Path)
    if ($bytes.Length -lt 256) { throw "Invalid PE binary: $Path" }
    $peOffset = [BitConverter]::ToInt32($bytes, 0x3c)
    $subsystemOffset = $peOffset + 24 + 68
    if ($peOffset -lt 0 -or $subsystemOffset + 2 -gt $bytes.Length) {
        throw "Invalid PE header: $Path"
    }
    $subsystem = [BitConverter]::ToUInt16($bytes, $subsystemOffset)
    if ($subsystem -ne 2) {
        throw "Desktop executable must use the Windows GUI subsystem; got PE subsystem $subsystem"
    }
}

function Install-GoTool([string]$Package) {
    $env:GOBIN = Join-Path $runtimeRoot 'bin'
    Invoke-NativeWithRetry "Go tool install ($Package)" 'go.exe' (@('install', '-trimpath', '-ldflags=-s -w', $Package))
}

function Prune-PythonTree([string]$Root) {
    if (-not (Test-Path -LiteralPath $Root)) { return }
    Get-ChildItem -LiteralPath $Root -Recurse -Directory -Force -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -in @('__pycache__', 'test', 'tests') } |
        Sort-Object FullName -Descending |
        ForEach-Object { Remove-Item -LiteralPath $_.FullName -Recurse -Force -ErrorAction SilentlyContinue }
    Get-ChildItem -LiteralPath $Root -Recurse -File -Force -ErrorAction SilentlyContinue |
        Where-Object { $_.Extension -in @('.pyc', '.pyo') } |
        ForEach-Object { Remove-Item -LiteralPath $_.FullName -Force }
}

function Materialize-PythonAliases {
    $interpreters = @(Get-ChildItem -LiteralPath (Join-Path $runtimeRoot 'runtimes\python') -Directory |
        Where-Object { -not ($_.Attributes -band [IO.FileAttributes]::ReparsePoint) -and (Test-Path (Join-Path $_.FullName 'python.exe')) })
    if ($interpreters.Count -ne 1) { throw 'Expected one real bundled Python interpreter before alias normalization.' }
    Invoke-Native (Join-Path $interpreters[0].FullName 'python.exe') @(
        '-B', (Join-Path $repoRoot 'desktop\scripts\normalize-windows-python.py'), $runtimeRoot
    )
}

function Copy-RuntimeApp {
    $appRoot = Join-Path $runtimeRoot 'app'
    New-Item -ItemType Directory -Force -Path $appRoot | Out-Null
    $excludedDirs = @(
        'node_modules',
        'test',
        'tests',
        'testdata',
        '__snapshots__',
        (Join-Path $repoRoot '.git'),
        (Join-Path $repoRoot '.github'),
        (Join-Path $repoRoot 'docs'),
        (Join-Path $repoRoot 'algorithm\lazyllm\docs'),
        (Join-Path $repoRoot 'algorithm\lazyllm\Tutorial'),
        (Join-Path $repoRoot 'output'),
        (Join-Path $repoRoot 'outputs'),
        (Join-Path $repoRoot 'tests'),
        (Join-Path $repoRoot 'local\build'),
        (Join-Path $repoRoot 'local\runtime'),
        (Join-Path $repoRoot 'desktop\build'),
        (Join-Path $repoRoot 'desktop\cache'),
        (Join-Path $repoRoot 'desktop\dist'),
        (Join-Path $repoRoot 'history-injection'),
        (Join-Path $repoRoot 'integrations\workbuddy-workflow\cdp-demo'),
        (Join-Path $repoRoot 'integrations\workbuddy-workflow\panel-demo'),
        (Join-Path $repoRoot 'integrations\workbuddy-workflow\panel'),
        (Join-Path $repoRoot 'skills\.runtime'),
        (Join-Path $repoRoot 'skills\research'),
        (Join-Path $repoRoot 'skills\review'),
        (Join-Path $repoRoot 'skills\search'),
        (Join-Path $repoRoot 'skills\featured'),
        (Join-Path $repoRoot 'desktop\electron\node_modules'),
        (Join-Path $repoRoot 'frontend\node_modules'),
        (Join-Path $repoRoot 'frontend\src'),
        (Join-Path $repoRoot 'frontend\public'),
        (Join-Path $repoRoot 'frontend\scripts'),
        (Join-Path $repoRoot '.codex-gocache'),
        (Join-Path $repoRoot '.codex-gomodcache'),
        (Join-Path $repoRoot '.pnpm-store')
    )
    $releaseBuild = $env:LAZYMIND_RELEASE_BUILD -eq 'true'
    if ($releaseBuild) { $excludedDirs += (Join-Path $repoRoot 'algorithm\lazyllm') }
    & robocopy.exe $repoRoot $appRoot /MIR /R:2 /W:1 /NFL /NDL /NJH /NJS /NP /XD @excludedDirs /XF '*.pyc' '*.pyo' '*_test.go' 'test_*.py' '*.test.js' '*.test.mjs' '*.test.ts' '*.test.tsx' '.DS_Store' '.env' '.coverage' 'config.env' 'config.win.env' 'lazymind-history-injection*.zip' 'README.md' 'README.CN.md'
    if ($LASTEXITCODE -gt 7) { throw "robocopy runtime app staging failed with code $LASTEXITCODE" }
    foreach ($relativePath in @('skills\research', 'skills\review', 'skills\search')) {
        Remove-GeneratedPath (Join-Path $appRoot $relativePath)
    }
    foreach ($relativePath in @('backend\core\core', 'backend\core\core.exe', 'algorithm\lazyllm\docs', 'algorithm\lazyllm\Tutorial', 'output', 'outputs')) {
        Remove-GeneratedPath (Join-Path $appRoot $relativePath)
    }
    # The packaged Core binary embeds these dictionaries. Keep their notices.
    foreach ($filename in @('ecdict-common.json.gz', 'freedict-eng-zho.json.gz')) {
        Remove-GeneratedPath (Join-Path $appRoot "backend\core\vocabulary\dictionary_data\$filename")
    }
    if (-not (Test-Path -LiteralPath (Join-Path $appRoot 'frontend\dist\index.html') -PathType Leaf)) {
        throw 'Desktop frontend dist is missing from staged runtime app.'
    }
    if (-not (Test-Path -LiteralPath (Join-Path $appRoot 'Makefile') -PathType Leaf)) {
        throw 'Desktop runtime repo marker Makefile is missing from staged runtime app.'
    }
    if (-not $releaseBuild -and -not (Test-Path -LiteralPath (Join-Path $appRoot 'algorithm\lazyllm\lazyllm') -PathType Container)) {
        throw 'Bundled LazyLLM source is missing from local desktop runtime app.'
    }
}

function Materialize-OfflineSkills {
    Remove-GeneratedPath (Join-Path $runtimeRoot 'builtin-skills')
    Remove-GeneratedPath (Join-Path $runtimeRoot 'featured-skills')
    $arguments = @(
        'run', './cmd/builtin-skill-bundle',
        '--sources', (Join-Path $repoRoot 'skills\builtin-sources.yaml'),
        '--lock', (Join-Path $repoRoot 'skills\builtin-skills.lock.json'),
        '--cache', (Join-Path $repoRoot 'desktop\cache\builtin-skills'),
        '--output', (Join-Path $runtimeRoot 'builtin-skills'),
        '--featured-sources', (Join-Path $repoRoot 'skills\featured'),
        '--featured-output', (Join-Path $runtimeRoot 'featured-skills'),
        '--frozen-lockfile',
        '--catalog-only'
    )
    Invoke-NativeWithRetry 'Builtin Skill catalog preparation' 'go.exe' $arguments (Join-Path $repoRoot 'backend\core')
}

function New-DeferredPythonRuntimeStage {
    $packagedRuntimeRoot = Join-Path $targetRoot 'runtime-installer'
    Remove-GeneratedPath $packagedRuntimeRoot
    New-Item -ItemType Directory -Force -Path $packagedRuntimeRoot | Out-Null

    Write-Host '==> Staging deferred Python runtime for the assisted installer'
    $pythonRuntimeRoot = Join-Path $runtimeRoot 'runtimes\python'
    $pythonDepsRoot = Join-Path $runtimeRoot 'deps\python'
    & robocopy.exe $runtimeRoot $packagedRuntimeRoot /MIR /R:2 /W:1 /NFL /NDL /NJH /NJS /NP /XD $pythonRuntimeRoot $pythonDepsRoot | Out-Null
    if ($LASTEXITCODE -gt 7) { throw "robocopy deferred runtime staging failed with code $LASTEXITCODE" }

    Add-Type -AssemblyName System.IO.Compression
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $archivePath = Join-Path $packagedRuntimeRoot 'python-runtime.zip'
    $archive = [IO.Compression.ZipFile]::Open($archivePath, [IO.Compression.ZipArchiveMode]::Create)
    try {
        foreach ($source in @(
            @{ Root = $pythonRuntimeRoot; Prefix = 'runtimes/python' },
            @{ Root = $pythonDepsRoot; Prefix = 'deps/python' }
        )) {
            if (-not (Test-Path -LiteralPath $source.Root -PathType Container)) {
                throw "Bundled Python source directory is missing: $($source.Root)"
            }
            # Compare release payloads by bytes. Directory enumeration order and
            # source mtimes vary across clean Windows builds of identical dependencies.
            [string[]]$relativePaths = @(Get-ChildItem -LiteralPath $source.Root -Recurse -File -Force | ForEach-Object {
                $_.FullName.Substring($source.Root.Length).TrimStart('\').Replace('\', '/')
            })
            [Array]::Sort($relativePaths, [StringComparer]::Ordinal)
            foreach ($relativePath in $relativePaths) {
                $entry = $archive.CreateEntry("$($source.Prefix)/$relativePath", [IO.Compression.CompressionLevel]::NoCompression)
                $entry.LastWriteTime = [DateTimeOffset]::new(2000, 1, 1, 0, 0, 0, [TimeSpan]::Zero)
                $inputFile = [IO.File]::OpenRead((Join-Path $source.Root $relativePath))
                try {
                    $entryStream = $entry.Open()
                    try { $inputFile.CopyTo($entryStream) } finally { $entryStream.Dispose() }
                } finally {
                    $inputFile.Dispose()
                }
            }
        }
    } finally {
        $archive.Dispose()
    }
    if (-not (Test-Path -LiteralPath $archivePath -PathType Leaf) -or (Get-Item -LiteralPath $archivePath).Length -eq 0) {
        throw 'Deferred Python runtime archive was not created.'
    }
    return $packagedRuntimeRoot
}

function Assert-WindowsPythonComponent {
    $components = Join-Path $repoRoot 'desktop\dist\python-components\windows-amd64'
    if (-not (Test-Path -LiteralPath (Join-Path $runtimeRoot 'config\milvus-windows-patch.json'))) {
        throw 'Windows Milvus fix missing; run a clean Windows build before resuming.'
    }
    Invoke-Native (Join-Path $runtimeRoot 'deps\python\algorithm\Scripts\python.exe') @(
        (Join-Path $repoRoot 'desktop\scripts\verify-python-components.py'),
        '--runtime', $runtimeRoot, '--bundle-dir', $components,
        '--require-windows-milvus-patch', '--report', (Join-Path $components 'verification.json')
    )
}

function Assert-UpdateBuildConfiguration {
    $updateSigningMode = if ($env:WIN_CSC_LINK -or $env:CSC_LINK) { 'authenticode' } else { 'none' }
    $updateArguments = @(
        (Join-Path $repoRoot 'desktop\scripts\prepare-update-build-config.mjs'),
        '--platform', 'windows', '--arch', 'amd64', '--signing-mode', $updateSigningMode,
        '--package', (Join-Path $electronRoot 'package.json')
    )
    Invoke-Native 'node.exe' ($updateArguments + @('--verify-helper', (Join-Path $runtimeRoot 'bin\lazymind-update-helper.exe')))
    $configuration = & node.exe @updateArguments
    if ($LASTEXITCODE -ne 0) { throw 'Unable to prepare public update build configuration' }
    return ($configuration -join '').Trim()
}

function Move-FinalWindowsInstaller {
    $builderInstaller = Join-Path $distRoot 'LazyMind-windows-x64-installer.exe'
    $finalInstaller = Join-Path $distRoot (New-WindowsInstallerFileName)
    if (-not (Test-Path -LiteralPath $builderInstaller -PathType Leaf)) {
        throw "Electron Builder did not produce $builderInstaller"
    }
    Move-Item -LiteralPath $builderInstaller -Destination $finalInstaller -Force
    Write-Host "Windows installer: $finalInstaller"
}

function Pack-SealedWindowsInstaller([string]$Prepackaged) {
    $expected = Join-Path $distRoot 'win-unpacked'
    if (-not $Prepackaged -or [IO.Path]::GetFullPath($Prepackaged) -ne $expected -or $env:WIN_CSC_LINK -or $env:CSC_LINK) {
        throw 'Expected the sealed Windows policy application and no Authenticode inputs'
    }
    Invoke-Native 'node.exe' @((Join-Path $repoRoot 'desktop\scripts\windows-policy-release.mjs'), '--app-root', $Prepackaged, '--verify')
    $manifestPath = Join-Path $Prepackaged 'resources\installed-manifest.json'
    $manifestHash = (Get-FileHash -LiteralPath $manifestPath -Algorithm SHA256).Hash
    $identity = & (Join-Path $Prepackaged 'resources\runtime\bin\lazymind-update-helper.exe') config | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0 -or $identity.status -ne 'enabled' -or $identity.config.mode -ne 'windows-policy') {
        throw 'Expected a sealed Windows release identity'
    }
    # An older prepackaged helper can still produce an ordinary full installer.
    $publishingUpdates = $env:LAZYMIND_WINDOWS_UPDATE_ENABLED -eq 'true'
    $capabilityRaw = & (Join-Path $Prepackaged 'resources\runtime\bin\lazymind-update-helper.exe') cdc-capability
    if ($LASTEXITCODE -eq 0) {
        $capability = $capabilityRaw | ConvertFrom-Json
        if ($capability.releaseId -cne $identity.config.releaseId -or $capability.windowsCDC -ne 1 -or $capability.windowsGuardedFull -ne 1 -or
            ($publishingUpdates -and $capability.windowsCDCGuard -ne 1)) {
            throw 'CDC capability differs from the sealed Windows release'
        }
    } elseif ($publishingUpdates) {
        throw 'The Windows update helper could not confirm its CDC handoff capability'
    }
    $emptyDirectories = @(
        foreach ($dir in [IO.Directory]::EnumerateDirectories($expected, '*', [IO.SearchOption]::AllDirectories)) {
            if ([IO.Directory]::GetFileSystemEntries($dir).Length -eq 0) {
                $dir.Substring($expected.Length + 1).Replace('\', '/')
            }
        }
    )
    # Keep electron-builder's intermediate uninstaller, NSIS output, and receipt
    # in one private build directory, including when two packers run concurrently.
    $packDir = Join-Path $targetRoot ('policy-pack-' + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $packDir | Out-Null
    try {
        $packResources = Join-Path $packDir 'installer-resources'
        Copy-Item -LiteralPath $installerResourcesRoot -Destination $packResources -Recurse
        $env:LAZYMIND_DESKTOP_INSTALLER_RESOURCES = $packResources
        $env:LAZYMIND_DESKTOP_OUTPUT_DIR = $packDir
        $env:LAZYMIND_NSIS_CAPTURE_UNINSTALLER = '1'
        # Prepackaged builds bypass electron-builder's afterPack/afterSign hooks.
        Invoke-Native 'node.exe' @((Join-Path $repoRoot 'desktop\scripts\write-windows-storage-metadata.cjs'), $Prepackaged, $packResources)
        Invoke-WindowsPackagingWithRetry 'nsis' -Prepackaged $Prepackaged
        if ((Get-FileHash -LiteralPath $manifestPath -Algorithm SHA256).Hash -ne $manifestHash) {
            throw 'Installed manifest changed during packaging'
        }
        $uninstaller = Get-Item -LiteralPath (Join-Path $packDir 'embedded-uninstaller.exe')
        if ($uninstaller.Length -le 0 -or ($uninstaller.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw 'Missing regular NSIS uninstaller in the sealed build'
        }
        $installer = Join-Path $packDir 'LazyMind-windows-x64-installer.exe'
        $proof = @{
            releaseId = $identity.config.releaseId
            packageSHA256 = (Get-FileHash -LiteralPath $installer -Algorithm SHA256).Hash.ToLowerInvariant()
            installedManifestSHA256 = $manifestHash.ToLowerInvariant()
            emptyDirectories = $emptyDirectories
            windowsUninstaller = @{
                size = $uninstaller.Length
                sha256 = (Get-FileHash -LiteralPath $uninstaller.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
            }
        }
        $proof | ConvertTo-Json -Compress | Set-Content -LiteralPath "$installer.build.json" -Encoding utf8
        $finalPath = Join-Path $distRoot (New-WindowsInstallerFileName)
        # The EXE appears in dist only after the matching receipt is in place.
        # File.Move never overwrites another packer's output.
        [IO.File]::Move("$installer.build.json", "$finalPath.build.json")
        try { [IO.File]::Move($installer, $finalPath) }
        catch {
            [IO.File]::Delete("$finalPath.build.json")
            throw
        }
        Write-Host "Windows installer: $finalPath"
    } finally {
        $env:LAZYMIND_DESKTOP_INSTALLER_RESOURCES = $installerResourcesRoot
        $env:LAZYMIND_DESKTOP_OUTPUT_DIR = $distRoot
        $env:LAZYMIND_NSIS_CAPTURE_UNINSTALLER = '0'
        Remove-GeneratedPath $packDir
    }
}

function Finalize-Desktop([ValidateSet('zip', 'installer', 'policy-stage')][string]$PackageKind = 'zip') {
    # Resume must not stamp a new identity onto old staged binaries. Re-evaluate
    # the current config/signing route, compare the helper, and require rebuild
    # on any change, before staging or packaging mutates the previous output.
    $updateConfig = Assert-UpdateBuildConfiguration
    $windowsPolicy = $false
    if ($updateConfig) {
        $windowsPolicy = ([Text.Encoding]::UTF8.GetString([Convert]::FromBase64String($updateConfig)) | ConvertFrom-Json).mode -eq 'windows-policy'
    }
    if ($windowsPolicy -ne ($PackageKind -eq 'policy-stage')) {
        throw 'A Windows policy installer requires the separate stage, seal and prepackaged actions'
    }
    $finalZipName = New-WindowsZipFileName
    Materialize-PythonAliases
    Prune-PythonTree (Join-Path $runtimeRoot 'runtimes\python')
    Prune-PythonTree (Join-Path $runtimeRoot 'deps\python')

    Write-Host '==> Staging runtime application files'
    Copy-RuntimeApp
    Assert-WindowsPythonComponent
    Invoke-Native 'node.exe' @((Join-Path $repoRoot 'desktop\scripts\stage-pdf-font.mjs'), $runtimeRoot)
    Write-Host '==> Materializing locked Skill previews and featured catalog'
    Materialize-OfflineSkills
    Invoke-Native (Join-Path $runtimeRoot 'deps\python\algorithm\Scripts\python.exe') @((Join-Path $repoRoot 'desktop\scripts\stage-featured-assets.py'), $runtimeRoot, '--quiet', '--bundle-unpublished')
    Write-Host '==> Preparing workflow example metadata (download during warmup by default)'
    Invoke-Native 'node.exe' @(
        (Join-Path $repoRoot 'desktop\scripts\stage-history-injection-package.mjs'),
        $runtimeRoot
    )
    Write-Host '==> Downloading and staging verified Pandoc runtime'
    Invoke-Native 'node.exe' @(
        (Join-Path $repoRoot 'desktop\scripts\stage-pandoc.mjs'),
        $runtimeRoot,
        '--target', 'windows-x64'
    )
    $trustedLocalMode = if ($env:LAZYMIND_TRUSTED_LOCAL_MODE -eq 'true') { 'true' } else { 'false' }
    if ($trustedLocalMode -eq 'true') {
        Write-Host '==> Trusted local mode enabled for this desktop package'
    }
    $runtimeManifestArguments = @(
        (Join-Path $repoRoot 'desktop\scripts\write-runtime-manifest.mjs'),
        $runtimeRoot,
        '--platform', 'windows',
        '--arch', 'amd64',
        '--trusted-local-mode', $trustedLocalMode,
        '--build-audience', $(if ([string]::IsNullOrWhiteSpace($env:LAZYMIND_DESKTOP_BUILD_AUDIENCE)) { 'production' } else { $env:LAZYMIND_DESKTOP_BUILD_AUDIENCE }),
        '--cloud-oauth-callback-mode', $(if ([string]::IsNullOrWhiteSpace($env:LAZYMIND_CLOUD_OAUTH_CALLBACK_MODE)) { 'direct' } else { $env:LAZYMIND_CLOUD_OAUTH_CALLBACK_MODE })
    )
    if (-not [string]::IsNullOrWhiteSpace($env:LAZYMIND_CLOUD_BASE_URL)) {
        $runtimeManifestArguments += @('--cloud-base-url', $env:LAZYMIND_CLOUD_BASE_URL)
    }
    if ($env:LAZYMIND_CLOUD_OAUTH_CALLBACK_MODE -eq 'localhost-relay') {
        $callbackPort = if ([string]::IsNullOrWhiteSpace($env:LAZYMIND_CLOUD_OAUTH_CALLBACK_PORT)) { '8443' } else { $env:LAZYMIND_CLOUD_OAUTH_CALLBACK_PORT }
        $runtimeManifestArguments += @('--cloud-oauth-callback-port', $callbackPort)
    }
    Invoke-Native 'node.exe' $runtimeManifestArguments
    Invoke-Native 'node.exe' @((Join-Path $repoRoot 'desktop\scripts\write-editable-ppt-dependency-config.mjs'), $runtimeRoot)
    $reparse = @(Get-ChildItem -LiteralPath $runtimeRoot -Recurse -Force -ErrorAction SilentlyContinue | Where-Object { $_.Attributes -band [IO.FileAttributes]::ReparsePoint })
    if ($reparse.Count -gt 0) {
        throw "Desktop runtime contains non-portable reparse points; first path: $($reparse[0].FullName)"
    }

    Write-Host '==> Packaging Electron Windows x64 application'
    New-Item -ItemType Directory -Force -Path $env:ELECTRON_CACHE | Out-Null
    New-Item -ItemType Directory -Force -Path $env:ELECTRON_BUILDER_CACHE | Out-Null
    Invoke-Native 'node.exe' @(
        (Join-Path $repoRoot 'desktop\scripts\generate-windows-icon.mjs'),
        (Join-Path $electronRoot 'assets\LazyMind.icns'),
        $env:LAZYMIND_DESKTOP_WINDOWS_ICON
    )
    $launcherConfig = if ($windowsPolicy) { $updateConfig } else { '' }
    Build-GoBinary (Join-Path $repoRoot 'local\local-runtime-manager') $desktopLauncherPath @('.\cmd\desktop-launcher') -WindowsGUI -UpdateConfiguration $launcherConfig
    Assert-WindowsGUISubsystem $desktopLauncherPath
    Invoke-NativeWithRetry 'Electron dependency install' 'pnpm.cmd' @('install', '--frozen-lockfile', '--prefer-offline') $electronRoot
    $verifyStoragePatch = @'
const fs = require('node:fs');
const path = require('node:path');
const { createRequire } = require('node:module');
const requireApp = createRequire(path.join(process.argv[1], 'package.json'));
const builderPackage = requireApp.resolve('electron-builder/package.json');
const libPackage = createRequire(builderPackage).resolve('app-builder-lib/package.json');
if (require(builderPackage).version !== '24.13.3' || require(libPackage).version !== '24.13.3') throw new Error('Storage template patch requires the reviewed builder version');
const root = path.dirname(libPackage);
for (const [file, token] of [
  ['templates/nsis/assistedInstaller.nsh', 'Call LMPrepareInstall'],
  ['templates/nsis/installSection.nsh', '!insertmacro LMPrepareExtract'],
  ['templates/nsis/include/extractAppPackage.nsh', '$LMStageRoot'],
  ['templates/nsis/include/installer.nsh', 'LazyMind has no consumer'],
]) if (!fs.readFileSync(path.join(root, file), 'utf8').includes(token)) throw new Error('Storage template patch was not applied: ' + file);
'@
    Invoke-Native 'node.exe' @('-e', $verifyStoragePatch, $electronRoot)
    Remove-GeneratedPath (Join-Path $distRoot 'win-unpacked')
    Remove-GeneratedPath (Join-Path $distRoot 'LazyMind-win-x64.zip')
    Remove-GeneratedPath (Join-Path $distRoot 'LazyMind-windows-x64.zip')
    Remove-GeneratedPath (Join-Path $distRoot 'LazyMind-windows-x64-installer.exe')
    if ($PackageKind -ne 'zip') {
        Remove-GeneratedPath $installerResourcesRoot
        New-Item -ItemType Directory -Force -Path $installerResourcesRoot | Out-Null
        $longestRuntimeRelativePath = Get-ChildItem -LiteralPath $runtimeRoot -Recurse -File |
            ForEach-Object { "resources\runtime\$($_.FullName.Substring($runtimeRoot.Length).TrimStart('\'))" } |
            Sort-Object Length -Descending |
            Select-Object -First 1
        if (-not $longestRuntimeRelativePath) {
            throw 'Cannot calculate the longest packaged runtime path.'
        }
        $maximumRelativePathLength = $longestRuntimeRelativePath.Length
        foreach ($venvName in @('algorithm', 'auth-service', 'channel-gateway')) {
            $venvRoot = Join-Path $runtimeRoot "deps\python\$venvName"
            $venvConfig = Join-Path $venvRoot 'pyvenv.cfg'
            if (-not (Test-Path -LiteralPath $venvConfig -PathType Leaf)) { continue }
            $temporaryConfig = "resources\runtime\deps\python\$venvName\.pyvenv.cfg.tmp-4294967295"
            $maximumRelativePathLength = [Math]::Max($maximumRelativePathLength, $temporaryConfig.Length)
            $homeLine = Get-Content -LiteralPath $venvConfig | Where-Object { $_ -match '^\s*home\s*=' } | Select-Object -First 1
            if (-not $homeLine) { throw "Python venv has no home entry: $venvConfig" }
            $homeName = Split-Path -Leaf (($homeLine -split '=', 2)[1].Trim())
            $pythonHome = Join-Path $runtimeRoot "runtimes\python\$homeName"
            $replacementFiles = Get-ChildItem -LiteralPath $pythonHome -File | Where-Object {
                $_.Name -eq 'python.exe' -or $_.Name -eq 'pythonw.exe' -or $_.Extension -eq '.dll'
            }
            foreach ($replacement in $replacementFiles) {
                $temporaryExecutable = "resources\runtime\deps\python\$venvName\Scripts\.$($replacement.Name).tmp-4294967295"
                $maximumRelativePathLength = [Math]::Max($maximumRelativePathLength, $temporaryExecutable.Length)
            }
        }
        [long]$expandedPythonBytes = 0
        foreach ($pythonRoot in @('runtimes\python', 'deps\python')) {
            $pythonFiles = Get-ChildItem -LiteralPath (Join-Path $runtimeRoot $pythonRoot) -Recurse -File
            $expandedPythonBytes += [long](($pythonFiles | Measure-Object -Property Length -Sum).Sum)
        }
        if ($expandedPythonBytes -le 0) { throw 'Cannot calculate the expanded Python payload size.' }
        $installerMetadata = @(
            "; Generated by build-windows-x64.ps1."
            "!define LAZYMIND_MAX_RELATIVE_PATH_LENGTH $maximumRelativePathLength"
            '!define LAZYMIND_MIN_FREE_SPACE_MB 64'
            "!define LAZYMIND_EXPANDED_PYTHON_BYTES $expandedPythonBytes"
            '!define LAZYMIND_SHIPPED_APP_BYTES 0'
            ''
        ) -join "`r`n"
        Set-Content -LiteralPath (Join-Path $installerResourcesRoot 'lazymind-installer-metadata.nsh') -Value $installerMetadata -NoNewline
        Build-GoBinary (Join-Path $repoRoot 'local\local-runtime-manager') (Join-Path $installerResourcesRoot 'lazymind-installer-maintenance.exe') @('.\cmd\installer-maintenance') -WindowsGUI
        $env:LAZYMIND_DESKTOP_RUNTIME_STAGE = New-DeferredPythonRuntimeStage
        if ($windowsPolicy) {
            Invoke-WindowsPackagingWithRetry 'dir'
            return
        }
        Invoke-WindowsPackagingWithRetry 'nsis'
        Move-FinalWindowsInstaller
        return
    }
    Invoke-WindowsPackagingWithRetry 'zip'
    $builderZip = Join-Path $distRoot 'LazyMind-win-x64.zip'
    $finalZip = Join-Path $distRoot $finalZipName
    if (-not (Test-Path -LiteralPath (Join-Path $distRoot 'win-unpacked\LazyMind.exe') -PathType Leaf)) {
        throw 'Electron Builder did not produce win-unpacked/LazyMind.exe'
    }
    if (-not (Test-Path -LiteralPath (Join-Path $distRoot 'win-unpacked\LazyMindApp.exe') -PathType Leaf)) {
        throw 'Electron Builder did not preserve the internal Electron executable as win-unpacked/LazyMindApp.exe'
    }
    if (-not (Test-Path -LiteralPath $builderZip -PathType Leaf)) {
        throw "Electron Builder did not produce $builderZip"
    }
    Move-Item -LiteralPath $builderZip -Destination $finalZip -Force
    Write-Host "Unpacked app: $(Join-Path $distRoot 'win-unpacked')"
    Write-Host "Portable ZIP: $finalZip"
}

function Build-Desktop([ValidateSet('zip', 'installer', 'policy-stage')][string]$PackageKind = 'zip') {
    Invoke-Doctor
    Remove-GeneratedPath $targetRoot
    New-Item -ItemType Directory -Force -Path (Join-Path $runtimeRoot 'bin') | Out-Null
    New-Item -ItemType Directory -Force -Path (Join-Path $runtimeRoot 'runtimes\python') | Out-Null
    New-Item -ItemType Directory -Force -Path (Join-Path $runtimeRoot 'deps\python') | Out-Null

    Install-FeishuCLI

    Write-Host '==> Building Go desktop runtime binaries'
    Build-GoBinary (Join-Path $repoRoot 'backend\feishu-credential-helper') (Join-Path $runtimeRoot 'bin\feishu-credential-helper.exe') @('.')
    (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $runtimeRoot 'bin\feishu-credential-helper.exe')).Hash.ToLowerInvariant() | Set-Content -Encoding ascii -NoNewline -LiteralPath (Join-Path $runtimeRoot 'bin\feishu-credential-helper.sha256')
    $githubAuthModule = Join-Path $repoRoot 'backend\github-auth-helper'
    $githubAuthBinary = Join-Path $runtimeRoot 'bin\github-auth-helper.exe'
    Build-GoBinary $githubAuthModule $githubAuthBinary @('.')
    (Get-FileHash -Algorithm SHA256 -LiteralPath $githubAuthBinary).Hash.ToLowerInvariant() | Set-Content -Encoding ascii -NoNewline -LiteralPath (Join-Path $runtimeRoot 'bin\github-auth-helper.sha256')
    $githubCLISource = (& go.exe -C $githubAuthModule list -m -f '{{.Dir}}' github.com/cli/cli/v2).Trim()
    if ($LASTEXITCODE -ne 0 -or -not $githubCLISource) { throw 'Could not locate the GitHub CLI dependency license' }
    $githubLicenseDir = Join-Path $runtimeRoot 'licenses\gh'
    New-Item -ItemType Directory -Force -Path $githubLicenseDir | Out-Null
    Copy-Item -LiteralPath (Join-Path $githubCLISource 'LICENSE') -Destination (Join-Path $githubLicenseDir 'LICENSE') -Force
    $desktopManager = Join-Path $runtimeRoot 'bin\local-runtime-manager.exe'
    Build-GoBinary (Join-Path $repoRoot 'local\local-runtime-manager') $desktopManager -WindowsGUI
    Assert-WindowsGUISubsystem $desktopManager
    $updateSigningMode = if ($env:WIN_CSC_LINK -or $env:CSC_LINK) { 'authenticode' } else { 'none' }
    $updateBuildConfig = & node (Join-Path $repoRoot 'desktop\scripts\prepare-update-build-config.mjs') --platform windows --arch amd64 --signing-mode $updateSigningMode --package (Join-Path $repoRoot 'desktop\electron\package.json')
    if ($LASTEXITCODE -ne 0) { throw 'Unable to prepare public update build configuration' }
    $updateBuildConfig = ($updateBuildConfig -join '').Trim()
    $updateHelper = Join-Path $runtimeRoot 'bin\lazymind-update-helper.exe'
    Invoke-NativeWithRetry 'Build update helper' 'go.exe' @('build', '-trimpath', '-buildvcs=false', "-ldflags=-s -w -X main.embeddedConfig=$updateBuildConfig", '-o', $updateHelper, '.\cmd\update-helper') (Join-Path $repoRoot 'local\local-runtime-manager')
    Invoke-Native $updateHelper @('config') $repoRoot
    foreach ($project in @('integrations\codex-workflow', 'integrations\workbuddy-workflow\connector')) {
        Invoke-Native 'pnpm.cmd' @('install', '--frozen-lockfile', '--prefer-offline') (Join-Path $repoRoot $project)
        Invoke-Native 'pnpm.cmd' @('build') (Join-Path $repoRoot $project)
    }
    $dshConnector = Join-Path $repoRoot 'integrations\dsh-workflow'
    Invoke-Native 'pnpm.cmd' @('install', '--frozen-lockfile', '--prefer-offline') $dshConnector
    Invoke-Native 'pnpm.cmd' @('bundle') $dshConnector
    Invoke-Native 'pnpm.cmd' @('stage-connectors', (Join-Path $runtimeRoot 'bin')) $dshConnector
    Build-GoBinary (Join-Path $repoRoot 'local\lazymind-cli') (Join-Path $runtimeRoot 'bin\lazymind.exe') @('.\cmd\lazymind')
    Build-GoBinary (Join-Path $repoRoot 'local\local-proxy') (Join-Path $runtimeRoot 'bin\local-proxy.exe') @('.\cmd\local-proxy')
    Build-GoBinary (Join-Path $repoRoot 'backend\core') (Join-Path $runtimeRoot 'bin\core.exe')
    Build-GoBinary (Join-Path $repoRoot 'backend\scan-control-plane') (Join-Path $runtimeRoot 'bin\scan-control-plane.exe') @('.\cmd\scan-control-plane')
    Build-GoBinary (Join-Path $repoRoot 'backend\file-watcher') (Join-Path $runtimeRoot 'bin\file-watcher.exe') @('.\cmd\main.go')
    Install-GoTool 'github.com/f1bonacc1/process-compose@v1.116.0'
    $caddyPreviousExperiment = $env:GOEXPERIMENT
    try {
        # Caddy 2.10.2 identifies json.RawMessage by its pre-JSONv2 reflection type.
        $env:GOEXPERIMENT = 'nojsonv2'
        Install-GoTool 'github.com/caddyserver/caddy/v2/cmd/caddy@v2.10.2'
    } finally {
        $env:GOEXPERIMENT = $caddyPreviousExperiment
    }

    Write-Host '==> Building frontend desktop dist'
    $env:VITE_LAZYMIND_MODE = 'desktop'
    Invoke-NativeWithRetry 'Frontend dependency install' 'pnpm.cmd' @('install', '--frozen-lockfile', '--prefer-offline') (Join-Path $repoRoot 'frontend')
    Invoke-Native 'pnpm.cmd' @('build') (Join-Path $repoRoot 'frontend')

    if ($env:LAZYMIND_RELEASE_BUILD -ne 'true' -and -not (Test-Path -LiteralPath (Join-Path $repoRoot 'algorithm\lazyllm\lazyllm') -PathType Container)) {
        Write-Host '==> Ensuring LazyLLM submodule source'
        Invoke-NativeWithRetry 'LazyLLM submodule checkout' 'git.exe' @('submodule', 'update', '--init', 'algorithm/lazyllm')
    }

    Write-Host '==> Preparing bundled Python runtime and venvs'
    Invoke-NativeWithRetry 'Python runtime download' 'uv.exe' @('python', 'install', '--install-dir', (Join-Path $runtimeRoot 'runtimes\python'), $pythonVersion)
    $python = (& uv.exe python find --managed-python --no-python-downloads --resolve-links $pythonVersion).Trim()
    if ($LASTEXITCODE -ne 0) { throw "uv python find exited with code $LASTEXITCODE" }
    if (-not $python) { throw 'uv python find returned an empty path' }
    $authVenv = Join-Path $runtimeRoot 'deps\python\auth-service'
    $channelGatewayVenv = Join-Path $runtimeRoot 'deps\python\channel-gateway'
    $algorithmVenv = Join-Path $runtimeRoot 'deps\python\algorithm'
    Invoke-Native 'uv.exe' @('venv', '--managed-python', '--no-python-downloads', '--relocatable', '--seed', '--link-mode', 'copy', '--python', $python, $authVenv)
    $authPython = Join-Path $authVenv 'Scripts\python.exe'
    Invoke-NativeWithRetry 'Auth service Python dependencies' 'uv.exe' @('pip', 'install', '--python', $authPython, '--link-mode', 'copy', '--strict', '-r', (Join-Path $repoRoot 'backend\auth-service\requirements.txt'))
    Invoke-Native 'uv.exe' @('venv', '--managed-python', '--no-python-downloads', '--relocatable', '--seed', '--link-mode', 'copy', '--python', $python, $channelGatewayVenv)
    $channelGatewayPython = Join-Path $channelGatewayVenv 'Scripts\python.exe'
    Invoke-NativeWithRetry 'Channel gateway Python dependencies' 'uv.exe' @('pip', 'install', '--python', $channelGatewayPython, '--link-mode', 'copy', '--strict', '-r', (Join-Path $repoRoot 'backend\channel-gateway\requirements.txt'))
    Invoke-Native 'uv.exe' @('venv', '--managed-python', '--no-python-downloads', '--relocatable', '--seed', '--link-mode', 'copy', '--python', $python, $algorithmVenv)
    $algorithmPython = Join-Path $algorithmVenv 'Scripts\python.exe'
    $lazyLLMVersion = if ($env:LAZYMIND_LAZYLLM_VERSION) { $env:LAZYMIND_LAZYLLM_VERSION } else { (Get-Content -LiteralPath (Join-Path $repoRoot 'LAZYLLM_VERSION') -Raw).Trim() }
    $effectiveComponentLock = Join-Path $targetRoot 'windows-amd64-requirements.lock'
    Invoke-Native $python @(
        (Join-Path $repoRoot 'desktop\scripts\materialize-python-component-lock.py'),
        (Join-Path $repoRoot 'desktop\python-components\windows-amd64-requirements.lock'),
        $effectiveComponentLock,
        $lazyLLMVersion
    )
    Write-Host '==> Installing the locked Windows algorithm dependencies for a separate RAG ZIP'
    Invoke-NativeWithRetry 'Locked Windows algorithm dependencies' 'uv.exe' @(
        'pip', 'install', '--python', $algorithmPython, '--link-mode', 'copy', '--strict',
        '-r', $effectiveComponentLock,
        '-r', (Join-Path $repoRoot 'algorithm\requirements.txt'),
        '-r', (Join-Path $repoRoot 'algorithm\requirements-local.txt')
    )
    Invoke-Native $algorithmPython @('-c', "import importlib.metadata as m; assert m.version('lazyllm') == '$lazyLLMVersion'")
    Invoke-Native $algorithmPython @((Join-Path $repoRoot 'desktop\scripts\patch-reader-imports.py'))
    Invoke-Native $algorithmPython @('-B', '-m', 'unittest', 'discover', '-s', (Join-Path $repoRoot 'tests'), '-p', 'test_desktop_windows_milvus.py', '-v')
    Write-Host '==> Applying the verified Windows Milvus storage fixes'
    Invoke-Native $algorithmPython @((Join-Path $repoRoot 'desktop\scripts\patch-windows-milvus.py'), $runtimeRoot)
    Write-Host '==> Pruning bundled Python runtime'
    $pythonPruneArgs = @(
        (Join-Path $repoRoot 'desktop\scripts\prune-python-runtime.py'),
        $runtimeRoot,
        '--apply',
        '--verify-doubao'
    )
    Invoke-Native $algorithmPython $pythonPruneArgs
    $components = Join-Path $repoRoot 'desktop\dist\python-components\windows-amd64'
    Remove-GeneratedPath $components
    $splitArgs = @(
        (Join-Path $repoRoot 'desktop\scripts\build-python-components.py'),
        $runtimeRoot, '--output', $components, '--slim-providers'
    )
    if ($env:LAZYMIND_DESKTOP_DEFER_CLUSTER -ne 'false') { $splitArgs += '--defer-cluster' }
    Invoke-Native $algorithmPython $splitArgs
    Copy-Item -LiteralPath (Join-Path $runtimeRoot 'config\milvus-windows-patch.json') -Destination $components

    Finalize-Desktop $PackageKind
}

Initialize-Environment
switch ($Action) {
    'doctor' { Invoke-Doctor }
    'build' { Build-Desktop }
    'installer' { Build-Desktop 'installer' }
    'stage-policy-installer' { Build-Desktop 'policy-stage' }
    'pack-policy-installer' { Pack-SealedWindowsInstaller $Prepackaged }
    'resume' { Invoke-Doctor; Finalize-Desktop }
    'resume-installer' { Invoke-Doctor; Finalize-Desktop 'installer' }
    'clean' {
        Remove-GeneratedPath $targetRoot
        Remove-GeneratedPath (Join-Path $distRoot 'win-unpacked')
        Remove-GeneratedPath (Join-Path $distRoot 'LazyMind-win-x64.zip')
        Remove-GeneratedPath (Join-Path $distRoot 'LazyMind-windows-x64.zip')
        Remove-GeneratedPath $installerResourcesRoot
        Remove-DistArtifacts 'LazyMind-windows-x64-????????-??????-*.zip'
        Remove-DistArtifacts 'LazyMind-windows-x64-installer-*.exe'
    }
    'clean-all' {
        Remove-GeneratedPath (Join-Path $repoRoot 'desktop\build')
        Remove-GeneratedPath $distRoot
        Remove-GeneratedPath (Join-Path $electronRoot 'node_modules')
    }
}
