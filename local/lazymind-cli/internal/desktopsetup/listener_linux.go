package desktopsetup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func ListenerProcessMatches(ctx context.Context, executable string, pid, port int) bool {
	process := filepath.Join("/proc", strconv.Itoa(pid))
	actual, err := os.Stat(filepath.Join(process, "exe"))
	if err != nil {
		return false
	}
	expected, err := os.Stat(executable)
	if err != nil || !os.SameFile(actual, expected) {
		return false
	}
	return processOwnsListener(ctx, process, loopbackListenerSockets(filepath.Join(process, "net", "tcp"), port))
}

func LoopbackListenerExecutable(ctx context.Context, port int) string {
	listeners := loopbackListenerSockets("/proc/net/tcp", port)
	if len(listeners) != 1 {
		return ""
	}
	processes, err := os.ReadDir("/proc")
	if err != nil {
		return ""
	}
	var executable string
	for _, process := range processes {
		if ctx.Err() != nil {
			return ""
		}
		if _, err := strconv.Atoi(process.Name()); err != nil {
			continue
		}
		path := filepath.Join("/proc", process.Name())
		if processOwnsListener(ctx, path, listeners) {
			if executable != "" {
				return "" // The socket might be shared by multiple processes.
			}
			executable, err = os.Readlink(filepath.Join(path, "exe"))
			if err != nil {
				return ""
			}
		}
	}
	return executable
}

func loopbackListenerSockets(path string, port int) map[string]bool {
	endpoint := fmt.Sprintf(":%04X", port)
	table, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	listeners := map[string]bool{}
	for _, line := range strings.Split(string(table), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 9 && fields[3] == "0A" &&
			(fields[1] == "0100007F"+endpoint || fields[1] == "00000000"+endpoint) {
			listeners["socket:["+fields[9]+"]"] = true
		}
	}
	return listeners
}

func processOwnsListener(ctx context.Context, process string, listeners map[string]bool) bool {
	fds, err := os.ReadDir(filepath.Join(process, "fd"))
	if err != nil {
		return false
	}
	for _, fd := range fds {
		if ctx.Err() != nil {
			return false
		}
		if target, err := os.Readlink(filepath.Join(process, "fd", fd.Name())); err == nil && listeners[target] {
			return true
		}
	}
	return false
}
