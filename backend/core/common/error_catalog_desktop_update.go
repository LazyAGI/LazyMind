package common

import "net/http"

func init() {
	for _, source := range []string{
		"component_selection_changed",
		"component_update_incompatible",
		"update_transaction_busy",
		"update_transaction_conflict",
	} {
		registerAdditionalErrorAlias(source, "Conflict", http.StatusConflict, ErrCodeConflict)
	}
	for _, source := range []string{
		"component_install_failed",
		"component_runtime_not_ready",
		"component_space_insufficient",
		"installed component runtime identity unavailable",
		"component_state_unknown",
	} {
		registerAdditionalErrorAlias(source, "Internal server error", http.StatusServiceUnavailable, ErrCodeInternal)
	}
	for _, source := range []string{
		"artifact_hash",
		"artifact_size",
		"component_archive_invalid",
		"component_file_invalid",
		"component_path_invalid",
		"component_target_verification_failed",
		"update_bootstrap_invalid",
	} {
		registerAdditionalErrorAlias(source, "Internal server error", http.StatusInternalServerError, ErrCodeInternal)
	}
}
