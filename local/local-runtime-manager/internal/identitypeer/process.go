package identitypeer

import (
	"errors"
	"net"
	"os"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

func Process(conn net.Conn, lookup func(uintptr) (int, error)) (desktopupdate.ProcessIdentity, error) {
	socket, ok := conn.(*net.UnixConn)
	if !ok {
		return desktopupdate.ProcessIdentity{}, os.ErrInvalid
	}
	raw, err := socket.SyscallConn()
	if err != nil {
		return desktopupdate.ProcessIdentity{}, err
	}
	var pid int
	var queryErr error
	err = raw.Control(func(fd uintptr) { pid, queryErr = lookup(fd) })
	if err != nil || queryErr != nil {
		return desktopupdate.ProcessIdentity{}, errors.Join(err, queryErr)
	}
	return desktopupdate.IdentifyProcess(pid)
}
