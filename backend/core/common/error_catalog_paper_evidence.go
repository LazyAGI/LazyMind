package common

import "net/http"

func init() {
	for _, source := range []string{
		"invalid paper evidence search",
		"invalid paper evidence query",
		"invalid paper evidence document selection",
	} {
		registerAdditionalErrorAlias(source, "Invalid request", http.StatusBadRequest, 2000103)
	}
	for _, source := range []string{
		"paper evidence account verification unavailable",
		"could not verify paper evidence documents",
	} {
		registerAdditionalErrorAlias(source, "Internal server error", http.StatusServiceUnavailable, ErrCodeInternal)
	}
}
