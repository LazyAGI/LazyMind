package common

import "net/http"

func init() {
	for _, source := range []string{"selected model unavailable", "selected model credential unavailable", "explanation too large"} {
		registerAdditionalErrorAlias(source, "Invalid request", http.StatusBadRequest, ErrCodeInvalidParams)
	}
	registerAdditionalErrorAlias("formula not found", "Resource not found", http.StatusNotFound, ErrCodeResourceAbsent)
	registerAdditionalErrorAlias("chart source evidence unavailable", "Invalid request", http.StatusUnprocessableEntity, ErrCodeInvalidParams)
	registerAdditionalErrorAlias("missing substantive formula reading", "Upstream service error", http.StatusBadGateway, 2000110)
}
