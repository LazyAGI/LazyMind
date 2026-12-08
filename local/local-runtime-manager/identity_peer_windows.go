package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

func identityPeerPID(fd uintptr) (int, error) {
	// Windows SDK afunix.h: SIO_AF_UNIX_GETPEERPID = _WSAIOR(IOC_VENDOR, 256).
	const getPeerPID = windows.IOC_OUT | windows.IOC_VENDOR | 256
	var pid, size uint32
	err := windows.WSAIoctl(windows.Handle(fd), getPeerPID, nil, 0,
		(*byte)(unsafe.Pointer(&pid)), uint32(unsafe.Sizeof(pid)), &size, nil, 0)
	if err != nil {
		return 0, err
	}
	// Some Winsock AF_UNIX providers fill the PID but report zero bytes.
	if pid == 0 || (size != 0 && size != uint32(unsafe.Sizeof(pid))) {
		return 0, os.ErrInvalid
	}
	return int(pid), nil
}

func identityPeerParent(pid int) (int, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(handle)
	var info windows.PROCESS_BASIC_INFORMATION
	size := uint32(unsafe.Sizeof(info))
	err = windows.NtQueryInformationProcess(handle, windows.ProcessBasicInformation, unsafe.Pointer(&info), size, nil)
	return int(info.InheritedFromUniqueProcessId), err
}

func identityPeerImagePath(pid int) (string, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(handle)
	path := make([]uint16, 32768)
	size := uint32(len(path))
	if err := windows.QueryFullProcessImageName(handle, 0, &path[0], &size); err != nil {
		return "", err
	}
	return windows.UTF16ToString(path[:size]), nil
}

// Only an opaque random token travels in the locator. Both endpoints resolve
// it under the account's OS-selected LocalAppData, independent of TMP/TEMP.
func windowsIdentityDirectory(token string) (string, error) {
	if len(token) != 32 {
		return "", os.ErrInvalid
	}
	if _, err := hex.DecodeString(token); err != nil {
		return "", os.ErrInvalid
	}
	base, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(base) || len(filepath.VolumeName(base)) != 2 {
		return "", os.ErrInvalid
	}
	return filepath.Join(base, "lm-id-"+token), nil
}

// Native file APIs need an extended path for a long local profile; the
// sockaddr itself must use the short, ordinary drive spelling.
func identityNativePath(path string) string {
	if len(path) >= 248 && filepath.IsAbs(path) && len(filepath.VolumeName(path)) == 2 {
		return `\\?\` + path
	}
	return path
}

func windowsIdentitySocketPath(dir string) (string, error) {
	path := filepath.Join(dir, "s")
	if len(path) < len(syscall.RawSockaddrUnix{}.Path) {
		return path, nil
	}
	// The private directory exists before this call. On volumes that provide
	// 8.3 names this also shortens a long or non-ASCII profile and the nonce.
	ptr, err := windows.UTF16PtrFromString(identityNativePath(dir))
	if err != nil {
		return "", err
	}
	n, err := windows.GetShortPathName(ptr, nil, 0)
	if err != nil {
		return "", err
	}
	if n == 0 || n > 32768 {
		return "", os.ErrInvalid
	}
	b := make([]uint16, n)
	n, err = windows.GetShortPathName(ptr, &b[0], n)
	if err != nil {
		return "", err
	}
	if n == 0 || n >= uint32(len(b)) {
		return "", os.ErrInvalid
	}
	path = filepath.Join(strings.TrimPrefix(windows.UTF16ToString(b[:n]), `\\?\`), "s")
	if len(path) >= len(syscall.RawSockaddrUnix{}.Path) {
		return "", os.ErrInvalid
	}
	return path, nil
}

type windowsIdentityListener struct {
	*net.UnixListener
	dir   string
	unpin func()
	once  sync.Once
	err   error
}

func (l *windowsIdentityListener) Close() error {
	l.once.Do(func() {
		l.err = l.UnixListener.Close()
		// On Windows unlink the socket after its listening handle is closed.
		err := os.Remove(filepath.Join(l.dir, "s"))
		if err != nil && !os.IsNotExist(err) {
			l.err = errors.Join(l.err, err)
		}
		l.unpin()
		if err := os.Remove(l.dir); err != nil && !os.IsNotExist(err) {
			l.err = errors.Join(l.err, err)
		}
	})
	return l.err
}

func listenIdentityPeer() (net.Listener, string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, "", err
	}
	token := hex.EncodeToString(random[:])
	dir, err := windowsIdentityDirectory(token)
	if err != nil {
		return nil, "", err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, "", err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return nil, "", err
	}
	name, err := windows.UTF16PtrFromString(identityNativePath(dir))
	if err != nil {
		return nil, "", err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	if err := windows.CreateDirectory(name, &sa); err != nil {
		return nil, "", err
	}
	keep, err := desktopupdate.PinWindowsUpdatePath(identityNativePath(dir), true)
	if err != nil {
		_ = os.Remove(dir)
		return nil, "", err
	}
	var ln *net.UnixListener
	path, err := windowsIdentitySocketPath(dir)
	if err == nil {
		ln, err = net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	}
	if err != nil {
		keep()
		_ = os.Remove(dir)
		return nil, "", err
	}
	ln.SetUnlinkOnClose(false)
	return &windowsIdentityListener{UnixListener: ln, dir: dir, unpin: keep}, token, nil
}

func dialIdentityPeer(ctx context.Context, token string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := windowsIdentityDirectory(token)
	if err != nil {
		return nil, err
	}
	keep, err := desktopupdate.PinWindowsUpdatePath(identityNativePath(dir), true)
	if err != nil {
		return nil, err
	}
	defer keep()
	path, err := windowsIdentitySocketPath(dir)
	if err != nil {
		return nil, err
	}
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}
