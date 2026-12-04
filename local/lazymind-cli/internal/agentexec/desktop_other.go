//go:build !windows && !darwin

package agentexec

import "context"

func platformDesktopInstalled(_ DesktopApplication, initialized bool) bool {
	return initialized
}

func platformDesktopApplication(DesktopApplication) string { return "" }

func platformDesktopApplications(context.Context, DesktopApplication) []string { return nil }
