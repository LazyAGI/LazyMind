//go:build !darwin && !linux && !windows

package desktopsetup

import "context"

func ListenerProcessMatches(context.Context, string, int, int) bool { return false }
func LoopbackListenerExecutable(context.Context, int) string        { return "" }
