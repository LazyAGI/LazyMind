// Package pythonpayload describes the deterministic transformations applied to bundled Python.
package pythonpayload

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// RelocatedWindowsConfig computes the packaged venv configuration for the current
// install path. Installation and ownership checks must agree on the exact bytes.
func RelocatedWindowsConfig(raw []byte, runtimeDir string) ([]byte, string, error) {
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	rewritten := false
	var newHome string
	for i, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "home =") {
			continue
		}
		oldHome := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "home ="))
		base := path.Base(strings.ReplaceAll(oldHome, "\\", "/"))
		if base == "." || base == ".." || !filepath.IsLocal(base) || strings.ContainsAny(base, "/:") {
			return nil, "", fmt.Errorf("invalid bundled Python home")
		}
		newHome = filepath.Join(runtimeDir, base)
		lines[i] = "home = " + newHome
		rewritten = true
		break
	}
	if !rewritten {
		return nil, "", fmt.Errorf("desktop Python venv config has no home entry")
	}
	for i, line := range lines {
		key, _, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "executable", "base-executable":
			lines[i] = strings.TrimSpace(key) + " = " + filepath.Join(newHome, "python.exe")
		case "base-prefix", "base-exec-prefix":
			lines[i] = strings.TrimSpace(key) + " = " + newHome
		}
	}
	return []byte(strings.Join(lines, "\n")), newHome, nil
}
