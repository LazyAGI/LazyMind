package workflowconnector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"lazymind/agentconnector/internal/localfile"
)

// ProvisionDesktop records the packaged releases seen by the Desktop service.
// The first run preserves existing selections. A change to a shipped release
// applies that release once. Reopening the same application keeps local edits
// and later changes to the selected release.
func ProvisionDesktop(ctx context.Context, home, executable string) error {
	distributed, err := hasPackage(executable)
	if err != nil || !distributed {
		return err
	}
	path := filepath.Join(home, "desktop-connector-distribution.json")
	releases := map[string]string{}
	body, err := os.ReadFile(path)
	if err == nil {
		if json.Unmarshal(body, &releases) != nil || releases == nil {
			return fmt.Errorf("invalid Desktop Workflow Connector distribution record at %s", path)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	var failures error
	changed := false
	for _, host := range distributionHosts(executable) {
		source, err := packaged(executable, host)
		if err == nil {
			err = source.verifyRelease("")
		}
		previous := releases[host]
		if err == nil {
			_, err = selectRelease(ctx, home, host, &source, previous != "" && previous != source.Release)
		}
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		if previous != source.Release {
			releases[host] = source.Release
			changed = true
		}
	}
	if changed {
		body, err := json.Marshal(releases)
		if err == nil {
			err = localfile.Write(path, body, 0600)
		}
		failures = errors.Join(failures, err)
	}
	return failures
}
