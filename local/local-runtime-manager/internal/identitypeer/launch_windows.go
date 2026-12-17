package identitypeer

import (
	"crypto/sha256"
	"encoding/json"
	"path/filepath"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

const LaunchEnv = "LAZYMIND_UPDATE_LAUNCH_PEER"

// The locator only addresses a socket. Both processes independently check
// the installed images and the live launcher -> Electron -> manager chain.
// The sealed Up worker has one additional manager parent.
func LaunchChain(manager, electron, launcher update.ProcessIdentity, runtimeRoot string) bool {
	app := filepath.Dir(filepath.Dir(runtimeRoot))
	managerPath := filepath.Join(app, "resources", "runtime", "bin", "local-runtime-manager.exe")
	matches := func(actor update.ProcessIdentity, expected string) bool {
		image, err := ImagePath(actor.PID)
		if err != nil || !update.SameWindowsStartupFile(image, expected) {
			return false
		}
		live, _ := update.SameProcess(actor)
		return live
	}
	parent := func(child update.ProcessIdentity) update.ProcessIdentity {
		pid, err := Parent(child.PID)
		if err != nil {
			return update.ProcessIdentity{}
		}
		p, err := update.IdentifyProcess(pid)
		if err != nil || p.StartID > child.StartID {
			return update.ProcessIdentity{}
		}
		return p
	}
	if !matches(manager, managerPath) {
		return false
	}
	p := parent(manager)
	if matches(p, managerPath) {
		p = parent(p)
	}
	return (electron.PID == 0 || p == electron) && matches(p, filepath.Join(app, "LazyMindApp.exe")) &&
		parent(p) == launcher && matches(launcher, filepath.Join(app, "LazyMind.exe"))
}

// No keys, paths, owner tokens or reusable result travel in the environment.
type LaunchRequest struct {
	Owner   [sha256.Size]byte
	Binding [sha256.Size]byte
}

func LaunchBinding(r *update.NativeRecord, cfg update.Config) [sha256.Size]byte {
	raw, _ := json.Marshal([]any{r, cfg})
	return sha256.Sum256(raw)
}

const (
	Verified    byte = 1
	Independent byte = 2
	Rejected    byte = 3
)
