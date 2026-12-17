package main

import (
	"context"
	"net"
	"os"
	"path/filepath"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/identitypeer"
)

func identityPeerProcess(conn net.Conn) (desktopupdate.ProcessIdentity, error) {
	return identitypeer.Process(conn, identityPeerPID)
}

func identityPeerDescends(ctx context.Context, child, ancestor desktopupdate.ProcessIdentity) bool {
	current := child
	// Allow the shells process-compose starts on Windows and macOS. Reused
	// parent PIDs cannot denote an instance that started after its child.
	for depth := 0; depth < 64 && ctx.Err() == nil; depth++ {
		if current.PID == ancestor.PID || current.StartID < ancestor.StartID {
			return false
		}
		parentPID, err := identityPeerParent(current.PID)
		if err != nil || parentPID <= 0 {
			return false
		}
		live, _ := desktopupdate.SameProcess(current)
		parent, err := desktopupdate.IdentifyProcess(parentPID)
		if !live || err != nil || parent.StartID > current.StartID {
			return false
		}
		if parent == ancestor {
			stillChild, _ := desktopupdate.SameProcess(child)
			return stillChild && ctx.Err() == nil
		}
		current = parent
	}
	return false
}

func identityPeerExecutable(actor desktopupdate.ProcessIdentity) (string, error) {
	path, err := identityPeerImagePath(actor.PID)
	if err != nil {
		return "", err
	}
	live, err := desktopupdate.SameProcess(actor)
	if err != nil {
		return "", err
	}
	if !live || !filepath.IsAbs(path) {
		return "", os.ErrInvalid
	}
	return path, nil
}
