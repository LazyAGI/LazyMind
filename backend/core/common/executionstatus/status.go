// Package executionstatus defines the spelling shared by Workflow and task APIs.
package executionstatus

const Canceled = "canceled"

// Normalize accepts the historical spelling only at persistence/protocol boundaries.
func Normalize(status string) string {
	if status == "cancelled" {
		return Canceled
	}
	return status
}
