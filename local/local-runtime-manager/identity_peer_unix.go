//go:build !windows

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// The address locates a socket. Only the kernel peer and the live process
// ancestry authorize use of the startup result.
type identityPeerListener struct {
	*net.UnixListener
	path string
}

func (l *identityPeerListener) Close() error {
	err := l.UnixListener.Close()
	if err != nil {
		return err
	}
	return os.Remove(filepath.Dir(l.path))
}

const abstractIdentityPrefix = "@lm-id-"

func listenIdentityPeer() (net.Listener, string, error) {
	// Linux releases abstract sockets when their handles close.
	if runtime.GOOS == "linux" {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return nil, "", err
		}
		name := abstractIdentityPrefix + hex.EncodeToString(nonce[:])
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: name})
		if err != nil {
			return nil, "", err
		}
		return listener, name, nil
	}
	// Darwin has no abstract namespace, and its per-user TMPDIR can approach
	// sockaddr_un's length limit. Protect the short pathname with a private directory.
	dir, err := os.MkdirTemp("/tmp", "lm-id-")
	if err != nil {
		return nil, "", err
	}
	path := filepath.Join(dir, "s")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	if err != nil {
		_ = os.Remove(dir)
		return nil, "", err
	}
	return &identityPeerListener{listener, path}, path, nil
}

func dialIdentityPeer(ctx context.Context, address string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if runtime.GOOS == "linux" {
		nonce, ok := strings.CutPrefix(address, abstractIdentityPrefix)
		if !ok || len(nonce) != 32 {
			return nil, os.ErrInvalid
		}
		if _, err := hex.DecodeString(nonce); err != nil {
			return nil, err
		}
	} else {
		dir := filepath.Dir(address)
		if filepath.Clean(address) != address || filepath.Dir(dir) != "/tmp" ||
			!strings.HasPrefix(filepath.Base(dir), "lm-id-") || filepath.Base(address) != "s" {
			return nil, os.ErrInvalid
		}
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", address)
}
