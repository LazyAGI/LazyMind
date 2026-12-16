//go:build windows

package assistantbridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const connectionRefused = windows.WSAECONNREFUSED

func ownerExited(pid int) bool {
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return true
		}
		// A WMI-launched process may not be permitted to open its owner.
		// Only a complete process-table scan can then prove that it exited.
		snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
		if err != nil {
			return false
		}
		defer windows.CloseHandle(snapshot)
		entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
		for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
			if entry.ProcessID == uint32(pid) {
				return false
			}
		}
		return errors.Is(err, windows.ERROR_NO_MORE_FILES)
	}
	defer windows.CloseHandle(handle)
	state, err := windows.WaitForSingleObject(handle, 0)
	return err == nil && state == windows.WAIT_OBJECT_0
}

func detachedProcessAttributes() *syscall.SysProcAttr {
	flags := uint32(syscall.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS)
	// A detached Assistant Bridge must outlive the connector launcher.
	if os.Getenv(foregroundLauncherJobEnv) == "1" || currentProcessInJob() {
		flags |= windows.CREATE_BREAKAWAY_FROM_JOB
	}
	return &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
}

func currentProcessInJob() bool {
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	return windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)), nil) == nil
}

func startBridgeProcess(command *exec.Cmd) (<-chan error, func(), error) {
	if err := command.Start(); err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			// Electron or its launcher may be in a Job that forbids breakaway.
			// WMI starts outside that Job, as the Desktop runtime guard does.
			return startBridgeOutsideJob(command)
		}
		return nil, nil, err
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	return done, func() { _ = command.Process.Kill() }, nil
}

func startBridgeOutsideJob(command *exec.Cmd) (<-chan error, func(), error) {
	log, ok := command.Stdout.(*os.File)
	if !ok {
		return nil, nil, errors.New("Assistant Bridge requires a log file")
	}
	directory, err := filepath.Abs(command.Dir)
	if err != nil {
		return nil, nil, fmt.Errorf("resolve Assistant Bridge working directory: %w", err)
	}
	logPath := log.Name()
	// The failed Go launch left an open writer. Release it before PowerShell
	// opens the same path using a sharing mode that disallows other writers.
	if err := log.Close(); err != nil {
		return nil, nil, fmt.Errorf("close Assistant Bridge log before WMI launch: %w", err)
	}
	// Keep inherited environment values out of observable process command lines.
	config, err := os.CreateTemp(filepath.Dir(logPath), ".bridge-launch-*.json")
	if err != nil {
		return nil, nil, err
	}
	defer os.Remove(config.Name())
	err = json.NewEncoder(config).Encode(bridgeBootstrapConfig(command, directory))
	closeErr := config.Close()
	if err != nil {
		return nil, nil, err
	}
	if closeErr != nil {
		return nil, nil, closeErr
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	launcher := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-EncodedCommand", bridgeBootstrapWMICommand(config.Name(), logPath))
	launcher.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	var diagnostics bytes.Buffer
	launcher.Stderr = &diagnostics
	output, err := launcher.Output()
	if err != nil {
		return nil, nil, fmt.Errorf("launch independent Assistant Bridge: %w: %s", err, strings.TrimSpace(diagnostics.String()))
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(output)))
	if err != nil || pid <= 0 {
		return nil, nil, fmt.Errorf("independent Assistant Bridge returned an invalid PID (stdout %d bytes, stderr %d bytes)", len(output), diagnostics.Len())
	}
	kill := func() {
		stop := exec.Command("taskkill.exe", "/PID", strconv.Itoa(pid), "/T", "/F")
		stop.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
		_ = stop.Run()
	}
	// WMI returns before the new PowerShell process has applied its config.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(config.Name()); errors.Is(err, os.ErrNotExist) {
			break
		}
		if ownerExited(pid) {
			return nil, nil, fmt.Errorf("independent Assistant Bridge exited during launch preparation; inspect %s", logPath)
		}
		if time.Now().After(deadline) {
			kill()
			return nil, nil, fmt.Errorf("independent Assistant Bridge launch preparation timed out; inspect %s", logPath)
		}
		time.Sleep(25 * time.Millisecond)
	}
	done := make(chan error, 1)
	go func() {
		for !ownerExited(pid) {
			time.Sleep(100 * time.Millisecond)
		}
		done <- errors.New("independent Assistant Bridge exited")
	}()
	return done, kill, nil
}

func bridgeBootstrapCommand(configPath, logPath string) string {
	quote := func(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }
	return "$configPath = " + quote(configPath) + "; $logPath = " + quote(logPath) + "\n" + bridgeBootstrapScript
}

func bridgeBootstrapWMICommand(configPath, logPath string) string {
	childCommand := "powershell.exe -NoProfile -NonInteractive -WindowStyle Hidden -EncodedCommand " + encodePowerShell(bridgeBootstrapCommand(configPath, logPath))
	return encodePowerShell(strings.Join([]string{
		"$ErrorActionPreference = 'Stop'",
		"$ProgressPreference = 'SilentlyContinue'",
		"$result = Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{ CommandLine = '" + childCommand + "' }",
		"if ($result.ReturnValue -ne 0) { throw \"Win32_Process.Create failed: $($result.ReturnValue)\" }",
		"[Console]::Out.WriteLine([uint32]$result.ProcessId)",
	}, "; "))
}

func bridgeBootstrapConfig(command *exec.Cmd, directory string) map[string]any {
	executable := command.Path
	launchFile := executable
	// CreateProcess limits the executable portion of its command line to
	// MAX_PATH. The staged executable is within the known working directory.
	if relative, err := filepath.Rel(directory, executable); err == nil && filepath.IsLocal(relative) {
		launchFile = ".\\" + relative
		if len(utf16.Encode([]rune(executable))) >= windows.MAX_PATH {
			if shortened := bridgeShortLaunchPath(directory, relative, executable); shortened != "" {
				launchFile = shortened
			}
		}
	}
	arguments := make([]string, 0, len(command.Args)-1)
	for _, argument := range command.Args[1:] {
		arguments = append(arguments, syscall.EscapeArg(argument))
	}
	return map[string]any{
		"launchFile": launchFile, "arguments": strings.Join(arguments, " "),
		"environment": command.Env, "directory": directory,
	}
}

func bridgeShortLaunchPath(directory, relative, executable string) string {
	long := directory
	if !strings.HasPrefix(long, `\\?\`) {
		if tail, unc := strings.CutPrefix(long, `\\`); unc {
			long = `\\?\UNC\` + tail
		} else {
			long = `\\?\` + long
		}
	}
	input, err := windows.UTF16PtrFromString(long)
	if err != nil {
		return ""
	}
	var output [windows.MAX_PATH]uint16
	count, err := windows.GetShortPathName(input, &output[0], uint32(len(output)))
	if err != nil || count >= uint32(len(output)) {
		return ""
	}
	alias := windows.UTF16ToString(output[:count])
	if tail, unc := strings.CutPrefix(alias, `\\?\UNC\`); unc {
		alias = `\\` + tail
	} else {
		alias = strings.TrimPrefix(alias, `\\?\`)
	}
	// Keep the staged build directory and file name intact for launchers and
	// sidecar lookup. The child keeps the original working directory and home.
	shortened := filepath.Join(alias, relative)
	if len(utf16.Encode([]rune(shortened))) >= windows.MAX_PATH {
		return ""
	}
	longInfo, err := os.Stat(executable)
	if err != nil {
		return ""
	}
	shortInfo, err := os.Stat(shortened)
	if err != nil || !os.SameFile(longInfo, shortInfo) {
		return ""
	}
	return shortened
}

const bridgeBootstrapScript = `
$ErrorActionPreference = 'Stop'
$stage = 'read launch configuration'
$process = $null
try {
    $config = Get-Content -LiteralPath $configPath -Raw -Encoding UTF8 | ConvertFrom-Json
    $stage = 'restore environment'
    foreach ($entry in $config.environment) {
        # -split avoids binding the limit to StringSplitOptions in Windows PowerShell.
        $pair = $entry -split '=', 2
        if ($pair.Count -eq 2 -and $pair[0]) { [Environment]::SetEnvironmentVariable($pair[0], $pair[1], 'Process') }
    }
    $stage = 'set working directory'
    Set-Location -LiteralPath $config.directory
    [Environment]::CurrentDirectory = (Get-Location).ProviderPath
    $stage = 'prepare executable'
    if (-not [IO.File]::Exists([string]$config.launchFile)) {
        throw [IO.FileNotFoundException]::new('Assistant Bridge executable unavailable')
    }

    $stage = 'start executable'
    $start = [Diagnostics.ProcessStartInfo]::new([string]$config.launchFile, [string]$config.arguments)
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardInput = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $log = [IO.Stream]::Synchronized([IO.File]::Open($logPath, [IO.FileMode]::Append, [IO.FileAccess]::Write, [IO.FileShare]::Read))
    try {
        $process = [Diagnostics.Process]::Start($start)
        $process.StandardInput.Close()
        $stdout = $process.StandardOutput.BaseStream.CopyToAsync($log)
        $stderr = $process.StandardError.BaseStream.CopyToAsync($log)
        $stage = 'confirm process creation'
        Remove-Item -LiteralPath $configPath
        $stage = 'wait for executable'
        $process.WaitForExit()
        [Threading.Tasks.Task]::WaitAll([Threading.Tasks.Task[]]@($stdout, $stderr))
        $status = $process.ExitCode
    } finally {
        $log.Dispose()
    }
    if ($status -ne 0) {
        [IO.File]::AppendAllText($logPath, "Assistant Bridge executable returned exit code $status" + [Environment]::NewLine)
    }
    exit $status
} catch {
    $failure = $_.Exception.GetBaseException()
    $detail = $failure.GetType().Name
    if ($failure -is [ComponentModel.Win32Exception]) { $detail += " $($failure.NativeErrorCode)" }
    [IO.File]::AppendAllText($logPath, "Assistant Bridge bootstrap failed during ${stage}: $detail" + [Environment]::NewLine)
    if ($null -ne $process -and -not $process.HasExited) { $process.Kill() }
    exit 1
} finally {
    if ($null -ne $process) { $process.Dispose() }
}
`

func encodePowerShell(script string) string {
	chars := utf16.Encode([]rune(script))
	encoded := make([]byte, len(chars)*2)
	for i, char := range chars {
		binary.LittleEndian.PutUint16(encoded[i*2:], char)
	}
	return base64.StdEncoding.EncodeToString(encoded)
}
