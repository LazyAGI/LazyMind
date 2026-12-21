package main

import (
	"context"
	"net"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/identitypeer"
)

func identityPeerPID(fd uintptr) (int, error)       { return identitypeer.PID(fd) }
func identityPeerParent(pid int) (int, error)       { return identitypeer.Parent(pid) }
func identityPeerImagePath(pid int) (string, error) { return identitypeer.ImagePath(pid) }
func identityNativePath(path string) string         { return identitypeer.NativePath(path) }

func listenIdentityPeer() (net.Listener, string, error) {
	listener, token, err := identitypeer.Listen()
	if err != nil {
		return nil, "", err
	}
	return listener, token, nil
}

func dialIdentityPeer(ctx context.Context, token string) (net.Conn, error) {
	return identitypeer.Dial(ctx, token)
}
