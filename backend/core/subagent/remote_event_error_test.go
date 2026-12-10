package subagent

import (
	"errors"
	"lazymind/core/common/taskdisplay"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRemoteEventErrorsPreserveRetryAndFencingBoundaries(t *testing.T) {
	for _, tc := range []struct {
		err     error
		status  int
		message string
	}{
		{errors.New("database is locked (517)"), 503, "Task event storage is busy"},
		{ErrStaleExecution, 409, "Task details changed"},
		{ErrTaskTerminal, 409, "Task execution has already ended"},
		{ErrPublicEventConflict, 409, "Task details changed"},
		{taskdisplay.ErrInvalidProcessStep, 400, "Task event could not be accepted"},
		{errors.New("private database path and payload"), 500, "Task event could not be saved"},
	} {
		message, status := remoteTaskEventError(tc.err)
		rec := httptest.NewRecorder()
		taskdisplay.ReplyError(rec, httptest.NewRequest("POST", "/", nil), message, status)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.message) || strings.Contains(rec.Body.String(), "private database") {
			t.Fatalf("unexpected reply: %d %s", rec.Code, rec.Body.String())
		}
	}
}
