package desktopupdate

import (
	"errors"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"path/filepath"
	"strings"
)

// The NSIS-generated uninstaller and its command belong to the installation.
// Select its existing per-user registration by exact product name and executable.
func WindowsDeltaRegistration(app, source, target string) (func() error, func(), error) {
	return windowsRegistrationHandles(app, source, target, true)
}

func windowsRegistrationHandles(app, source, target string, writable bool) (func() error, func(), error) {
	const uninstall = `Software\Microsoft\Windows\CurrentVersion\Uninstall`
	want := filepath.Join(app, "Uninstall LazyMind.exe")
	unpin, err := PinWindowsUpdatePath(want, false)
	if err != nil {
		return nil, nil, err
	}
	var selected []registry.Key
	var selectedName string
	cleanup := func() {
		unpin()
		for _, key := range selected {
			key.Close()
		}
	}
	for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
		parent, err := registry.OpenKey(registry.CURRENT_USER, uninstall, registry.ENUMERATE_SUB_KEYS|view)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		names, err := parent.ReadSubKeyNames(-1)
		parent.Close()
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		for _, name := range names {
			key, err := registry.OpenKey(registry.CURRENT_USER, uninstall+`\`+name, registry.QUERY_VALUE|view)
			if err != nil {
				continue
			}
			display, _, _ := key.GetStringValue("DisplayName")
			command, _, _ := key.GetStringValue("UninstallString")
			version, _, _ := key.GetStringValue("DisplayVersion")
			key.Close()
			if display != "LazyMind" {
				continue
			}
			args, err := windows.DecomposeCommandLine(command)
			expectedFlags := len(args) == 1 || len(args) == 2 && strings.EqualFold(args[1], "/currentuser")
			if err != nil || !expectedFlags || !strings.EqualFold(args[0], want) || (version != source && version != target) || (selectedName != "" && !strings.EqualFold(selectedName, name)) {
				cleanup()
				return nil, nil, errors.New("inconsistent LazyMind uninstall entry")
			}
			access := uint32(registry.QUERY_VALUE) | view
			if writable {
				access |= registry.SET_VALUE
			}
			key, err = registry.OpenKey(registry.CURRENT_USER, uninstall+`\`+name, access)
			if err != nil {
				cleanup()
				return nil, nil, err
			}
			selected = append(selected, key)
			selectedName = name
		}
	}
	if len(selected) == 0 {
		cleanup()
		return nil, nil, errors.New("missing LazyMind uninstall entry")
	}
	return func() error {
		for _, key := range selected {
			if err := key.SetStringValue("DisplayVersion", target); err != nil {
				return err
			}
			value, _, err := key.GetStringValue("DisplayVersion")
			if err != nil || value != target {
				return failure("native_install_registration", err)
			}
		}
		return nil
	}, cleanup, nil
}

func pinRegisteredWindowsUninstaller(app, version string) (func(), error) {
	_, release, err := windowsRegistrationHandles(app, version, version, false)
	return release, err
}
