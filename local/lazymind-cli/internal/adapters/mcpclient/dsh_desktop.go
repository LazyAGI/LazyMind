package mcpclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/connectorlauncher"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/localfile"
	"lazymind/agentconnector/internal/workflowconnector"
)

var dshDesktopProfiles = []string{"desktop", "web"}

func (a *Adapter) dshProfile() string {
	if a.dshTarget != "" {
		return a.dshTarget
	}
	return dshProfileName()
}

func (a *Adapter) dshConfigPath() string {
	return filepath.Join(dshHome(), "profiles", a.dshProfile(), "cordis.patch.yml")
}

func (a *Adapter) desktopDSHMode() bool {
	if a.kind != DeepSeekHarness || a.dshTarget != "" {
		return false
	}
	_, err := agentexec.FindDSHDesktopCLI()
	if err == nil || pathExists(filepath.Join(dshHome(), "profiles", "desktop")) || pathExists(a.dshRecordPath()) {
		return true
	}
	// Preserve an explicitly configured legacy CLI or existing Web installation.
	// A new installation receives the Desktop prerequisites by default.
	return strings.TrimSpace(connectorconfig.Value("LAZYMIND_DSH_PATH")) == "" && !pathExists(filepath.Join(dshHome(), "profiles", "web", "package.json"))
}

func (a *Adapter) forDSHProfile(name, cli string) *Adapter {
	copy := *a
	copy.dshTarget, copy.dshCLI = name, cli
	return &copy
}

// Records preserve retry intent and diagnostics. Readiness is checked against disk.
type dshInstallRecord struct {
	Action            string            `json:"action,omitempty"`
	PendingDisconnect bool              `json:"pending_disconnect,omitempty"`
	Root              string            `json:"root"`
	Profiles          map[string]string `json:"profiles"`
}

func (a *Adapter) dshRecordPath() string {
	sum := sha256.Sum256([]byte(dshHome()))
	return filepath.Join(a.home, "integrations", "dsh-"+hex.EncodeToString(sum[:16])+".json")
}

func (a *Adapter) dshRecord() (dshInstallRecord, error) {
	r := dshInstallRecord{Root: dshHome(), Profiles: map[string]string{}}
	body, err := os.ReadFile(a.dshRecordPath())
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return r, err
	}
	if r.Root != dshHome() || r.Profiles == nil {
		return r, errors.New("invalid DSH installation record")
	}
	return r, nil
}

func validDSHDesktopManifest() error {
	path := filepath.Join(dshHome(), "profiles", "desktop", "package.json")
	body, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("start DSH Desktop once before connecting (%s): %w", path, err)
	}
	var manifest struct {
		DSH struct {
			Profile struct {
				Bundles []string `json:"bundles"`
			} `json:"profile"`
		} `json:"dsh"`
	}
	if err := json.Unmarshal(body, &manifest); err != nil {
		return fmt.Errorf("invalid Desktop manifest %s: %w", path, err)
	}
	for _, bundle := range manifest.DSH.Profile.Bundles {
		if bundle == "@deepseek-ai/dsh-web-app" {
			return nil
		}
	}
	return fmt.Errorf("Desktop manifest %s is incomplete; start DSH Desktop once", path)
}

// DSH's plugin add command selects newly added bundles, but leaves existing
// dependencies unselected. An explicit LazyMind connection should enable its bundle.
func enableDSHWorkflowBundle(ctx context.Context, profile string) error {
	path := filepath.Join(profile, "package.json")
	unlock, err := lockDSHPatch(ctx, path)
	if err != nil {
		return err
	}
	defer unlock()

	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var manifest, dsh, settings map[string]json.RawMessage
	var bundles []string
	if err := json.Unmarshal(body, &manifest); err != nil {
		return err
	}
	if err := json.Unmarshal(manifest["dsh"], &dsh); err != nil {
		return err
	}
	if err := json.Unmarshal(dsh["profile"], &settings); err != nil {
		return err
	}
	if err := json.Unmarshal(settings["bundles"], &bundles); err != nil {
		return err
	}
	if slices.Contains(bundles, dshWorkflowPackage) {
		return nil
	}
	var dependencies map[string]string
	if err := json.Unmarshal(manifest["dependencies"], &dependencies); err != nil {
		return err
	}
	if dependencies[dshWorkflowPackage] == "" {
		return errors.New("DSH Workflow is not a profile dependency")
	}
	if _, err := dshModuleVersion(profile, dshWorkflowPackage); err != nil {
		return fmt.Errorf("read installed DSH Workflow bundle: %w", err)
	}
	settings["bundles"], err = json.Marshal(append(bundles, dshWorkflowPackage))
	if err != nil {
		return err
	}
	dsh["profile"], err = json.Marshal(settings)
	if err != nil {
		return err
	}
	manifest["dsh"], err = json.Marshal(dsh)
	if err != nil {
		return err
	}
	body, err = json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return writeConfigFile(path, append(body, '\n'))
}

// Catch hand-written entries, including entries in multi-row inserts. We only
// edit the exact row shape created by this installation.
func hasLazyMindEntry(node *yaml.Node) bool {
	if node == nil {
		return false
	}
	if node.Kind == yaml.MappingNode && (scalarValue(node, "id") == "mcp-lazymind" || scalarValue(node, "id") == dshWorkflowRow || scalarValue(node, "serverName") == serverName) {
		return true
	}
	for _, child := range node.Content {
		if hasLazyMindEntry(child) {
			return true
		}
	}
	return false
}

func (a *Adapter) checkDSHOwnership() error {
	path := a.dshConfigPath()
	doc, err := readYAMLDocument(path)
	if err != nil {
		return err
	}
	return checkDSHOwnership(path, doc, dshConfigState(doc, filepath.Dir(path), a.self, a.home, a.hostID))
}

func checkDSHOwnership(path string, doc *yaml.Node, state managedConfigState) error {
	mcpCount, workflowCount := 0, 0
	for _, row := range yamlSequence(doc).Content {
		if dshEntryID(row) == "mcp-lazymind" {
			plugin := mappingValue(row, "insert").Content[0]
			config := mappingValue(plugin, "config")
			if scalarValue(plugin, "name") != "@deepseek-ai/dsh-mcp-client" ||
				scalarValue(config, "transport") != "stdio" || scalarValue(config, "serverName") != serverName {
				return fmt.Errorf("unsupported LazyMind entry in %s", path)
			}
			mcpCount++
		} else if scalarValue(row, "id") == dshWorkflowRow {
			workflowCount++
		} else if hasLazyMindEntry(row) {
			return fmt.Errorf("unsupported LazyMind entry in %s", path)
		}
	}

	if mcpCount > 1 || workflowCount > 1 {
		return fmt.Errorf("duplicate LazyMind entries in %s", path)
	}
	if state.configured && state.managedHome == "" || state.workflowOccupied {
		return fmt.Errorf("unsupported LazyMind entry in %s", path)
	}
	return nil
}

type dshDesktopRuntime struct {
	cli         string
	cliErr      error
	manifestErr error
	inspection  dshRuntimeInspection
	issue       *agentintegration.Issue
}

func (a *Adapter) inspectDSHDesktop(ctx context.Context) dshDesktopRuntime {
	var result dshDesktopRuntime
	result.cli, result.cliErr = agentexec.FindDSHDesktopCLI()
	result.manifestErr = validDSHDesktopManifest()
	if result.cliErr == nil && result.manifestErr == nil {
		var err error
		result.inspection, err = a.inspectDSH(ctx, result.cli)
		result.issue = dshInspectionIssue(result.inspection, err, result.cli)
	} else if result.cliErr == nil && pathExists(filepath.Join(dshHome(), "profiles", "desktop", "package.json")) {
		result.issue = dshIssue("dependency_environment", filepath.Join(dshHome(), "profiles", "desktop"))
	}
	return result
}

// Configuration stays enabled until disconnection succeeds. Keep the pending
// user action separate so status reads and live heartbeats cannot complete it.
func (a *Adapter) inspectDSHPendingDisconnect(ctx context.Context, s *agentintegration.Status) {
	if !a.desktopDSHMode() {
		return
	}
	r, err := a.dshRecord()
	if err != nil || !r.PendingDisconnect || !s.CanDisconnect {
		return
	}
	s.RetryAction = "disconnect"
	// Preserve actionable configuration failures, including partially removed profiles.
	if s.Issue != nil || s.State == agentintegration.Failed || s.State == agentintegration.Conflict {
		return
	}
	cli, err := agentexec.FindDSHDesktopCLI()
	var running bool
	if err == nil {
		running, err = a.isDSHDesktopRunning(ctx, cli)
	}
	if err != nil {
		s.State, s.Issue = agentintegration.Failed, dshIssue("process_inspection_failed", "")
		sanitizeDSHStatus(s)
		return
	}
	if running {
		*s = agentintegration.RequireQuit(*s, "disconnect")
		return
	}
	s.State = agentintegration.ActionRequired
	s.Issue = &agentintegration.Issue{Code: "disconnect_pending"}
	s.Message = "DeepSeek Harness has quit. Retry disconnection to finish."
}

// Re-read managed files on every call. A disconnect never changes dependencies,
// so it can reuse its runtime inspection while checking fresh configuration.
func (a *Adapter) dshDesktopStatusWithRuntime(runtime dshDesktopRuntime, configurations []configInspection) (s agentintegration.Status, details []agentintegration.Inspection) {
	defer func() {
		sanitizeDSHStatus(&s)
		details = a.inspectConfiguration(&s, configurations)
	}()
	s = agentintegration.Status{Agent: string(DeepSeekHarness), DisplayName: "DeepSeek Harness", State: agentintegration.Ready}
	cli, cliErr, manifestErr := runtime.cli, runtime.cliErr, runtime.manifestErr
	s.Requirements = []agentintegration.Requirement{
		{ID: "dsh_desktop", Description: "Install DeepSeek Harness Desktop.", Satisfied: cliErr == nil},
		{ID: "dsh_desktop_initialized", Description: "Start DSH Desktop once before connecting.", Satisfied: manifestErr == nil},
	}
	inspection, runtimeIssue := runtime.inspection, runtime.issue
	record, err := a.dshRecord()
	if err != nil {
		return agentintegration.Fail(s, err.Error()), nil
	}
	global := configurations[0]
	if global.err != nil {
		return agentintegration.Fail(s, global.err.Error()), nil
	}
	conflict := hasLazyMindEntry(global.dshDocument)
	if conflict {
		s.Message = "Hand-written LazyMind configuration conflicts with this connection: " + global.path
	}
	complete, partial, failed := 0, false, false
	for index, name := range dshDesktopProfiles {
		target := a.forDSHProfile(name, cli)
		for _, inspected := range inspection.Profiles {
			if inspected.Name == name {
				target.dshMCPReady = inspected.Diagnostic == "" && inspected.MCPPath != "" && inspected.MCPVersion != ""
			}
		}
		p := agentintegration.ProfileStatus{Name: name, State: agentintegration.Ready}
		config := configurations[index+1]
		state, err := config.state, config.err
		if err == nil {
			err = checkDSHOwnership(config.path, config.dshDocument, state)
		}
		if err != nil {
			p.State, p.Message = agentintegration.Conflict, err.Error()
			conflict = true
		} else {
			managed := state.configured
			_, recorded := record.Profiles[name]
			s.CanDisconnect = s.CanDisconnect || managed || recorded
			partial = partial || managed
			if managed && !state.owned || state.workflowMismatch {
				p.State = agentintegration.Conflict
			}
			if managed && state.current && !state.workflowMismatch && target.dshWorkflowInstalled() {
				p.State = agentintegration.Enabled
				complete++
			}
			if message := record.Profiles[name]; message != "" {
				p.State, p.Message = agentintegration.Failed, message
				if s.Issue == nil {
					s.Issue = dshRecordedIssue(message, name)
				}
				failed = true
			}
		}
		s.Profiles = append(s.Profiles, p)
		if p.Message != "" {
			if s.Message != "" {
				s.Message += "\n"
			}
			s.Message += name + ": " + p.Message
		}
	}
	s.CanConnect = !conflict && cliErr == nil && manifestErr == nil && runtimeIssue == nil
	switch {
	case runtimeIssue != nil:
		s.State, s.Issue = agentintegration.Failed, runtimeIssue
	case conflict:
		s.State = agentintegration.Conflict
	case complete == len(dshDesktopProfiles) && !failed:
		s.State = agentintegration.Enabled
		s.Message = "Desktop and Web are configured. Restart DSH to activate plugins. This is installation status, not online status."
	case cliErr != nil:
		s.State = agentintegration.RequirementsMissing
		s.Message = cliErr.Error()
	case manifestErr != nil:
		s.State = agentintegration.RequirementsMissing
		s.Message = manifestErr.Error()
	case partial || failed:
		s.State = agentintegration.Failed
		if s.Message == "" {
			s.Message = "DSH connection is incomplete. Retry to finish Desktop and Web, or disconnect to remove managed settings."
		}
	}
	if s.CanDisconnect && record.Action == "disconnect" && s.State != agentintegration.Enabled {
		s.RetryAction = "disconnect"
	}
	return s, nil
}

func (a *Adapter) runBundledDSHPlugin(ctx context.Context, profile string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var output strings.Builder
	err := (agentexec.StreamCommand{Binary: a.dshCLI, Arguments: append([]string{"plugin", "--profile", profile}, args...), Environment: agentexec.SafeEnvironment("DSH_HOME=" + dshHome())}).Run(ctx, func(line []byte) error {
		if output.Len() < 8192 {
			output.Write(line)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("DSH %s installation failed: %w (%s)", profile, err, strings.TrimSpace(output.String()))
	}
	return nil
}

type dshFileSnapshot struct {
	path   string
	body   []byte
	exists bool
}

func snapshotDSHFile(path string) (dshFileSnapshot, error) {
	body, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return dshFileSnapshot{}, err
	}
	return dshFileSnapshot{path, body, err == nil}, nil
}
func (s dshFileSnapshot) restore() error {
	if s.exists {
		return writeConfigFile(s.path, s.body)
	}
	err := os.Remove(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Package manager changes are intentionally retained. Roll back only the
// profile patch and pairing if publication of the managed connection fails.
func (a *Adapter) changeDSHProfile(ctx context.Context, source *workflowconnector.Installation) (err error) {
	connect := source != nil
	unlock, err := a.lockDSHProfile(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := a.checkDSHOwnership(); err != nil {
		return err
	}
	if a.dshProfile() != "desktop" {
		if running, err := a.dshProfileRunning(); err != nil {
			return err
		} else if running {
			return errors.New("fully quit the selected DSH profile before changing its connection")
		}
	}
	// Cooperate with DSH's atomic writer, which uses an exclusive .lock file.
	if err = os.MkdirAll(filepath.Dir(a.dshConfigPath()), 0700); err != nil {
		return err
	}
	var unlockPatch func()
	publishing := false
	var snapshots []dshFileSnapshot
	lockPatch := func() error {
		var e error
		unlockPatch, e = lockDSHPatch(ctx, a.dshConfigPath())
		if e != nil {
			return e
		}
		if e = a.checkDSHOwnership(); e != nil {
			return e
		}
		for i, s := range snapshots {
			snapshots[i], e = snapshotDSHFile(s.path)
			if e != nil {
				return e
			}
		}
		publishing = true
		return nil
	}
	defer func() {
		if unlockPatch != nil {
			unlockPatch()
		}
	}()
	if !connect {
		if err = lockPatch(); err != nil {
			return err
		}
		state, err := readDSHConfig(a.dshConfigPath(), a.self, a.home, a.hostID)
		if err != nil {
			return err
		}
		if (state.configured && !state.owned) || state.workflowMismatch {
			return nil
		}
	}
	patch, err := snapshotDSHFile(a.dshConfigPath())
	if err != nil {
		return err
	}
	connection, err := snapshotDSHFile(connectorconfig.Path(a.home, string(DeepSeekHarness), filepath.Dir(a.dshConfigPath())))
	if err != nil {
		return err
	}
	snapshots = []dshFileSnapshot{patch, connection}
	if connect {
		store, e := credentials.NewStore(a.home, "")
		if e != nil {
			return e
		}
		account, e := store.AccountScope()
		if e != nil {
			return e
		}
		sum := sha256.Sum256([]byte(account + "\x00" + filepath.Dir(a.dshConfigPath())))
		pair, e := snapshotDSHFile(filepath.Join(a.home, "workflow-hosts", "dsh-"+hex.EncodeToString(sum[:16])+".json"))
		if e != nil {
			return e
		}
		snapshots = append(snapshots, pair)
	} else {
		doc, e := readYAMLDocument(a.dshConfigPath())
		if e != nil {
			return e
		}
		for _, row := range yamlSequence(doc).Content {
			if scalarValue(row, "id") != dshWorkflowRow {
				continue
			}
			file := scalarValue(mappingValue(row, "config"), "pairingFile")
			if reference := scalarValue(mappingValue(row, "config"), "connectorConfig"); reference != "" {
				connection, loadErr := loadLocalConnection(reference, a.home, a.hostID, DeepSeekHarness, filepath.Dir(a.dshConfigPath()))
				file = ""
				if loadErr == nil {
					file = connection.PairingFile
				}
			}
			if file != "" && filepath.Dir(filepath.Clean(file)) != filepath.Join(a.home, "workflow-hosts") {
				file = ""
			}

			if file != "" {
				pair, e := snapshotDSHFile(file)
				if e != nil {
					return e
				}
				snapshots = append(snapshots, pair)
			}
		}
	}
	defer func() {
		if err != nil && publishing {
			for _, s := range snapshots {
				err = errors.Join(err, s.restore())
			}
		}
	}()
	if connect {
		if err = a.installDSHWorkflow(ctx, *source, lockPatch); err != nil {
			return err
		}
		if err = writeManagedConfig(DeepSeekHarness, a.dshConfigPath(), a.self, a.home, a.hostID, true); err != nil {
			return err
		}
		if a.dshCLI != "" {
			if err = enableDSHWorkflowBundle(ctx, filepath.Dir(a.dshConfigPath())); err != nil {
				return fmt.Errorf("enable installed DSH Workflow bundle: %w", err)
			}
		}
		return nil
	}
	if err = a.disconnectDSHWorkflow(); err != nil {
		return err
	}
	return removeManagedConfig(DeepSeekHarness, a.dshConfigPath(), a.home, a.hostID)
}

func (a *Adapter) changeDSHDesktop(ctx context.Context, connect bool, operation *agentintegration.Operation) agentintegration.Status {
	timeout := 45 * time.Second // Leave room inside the host's 60-second disconnect budget.
	if connect {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	runtime := a.inspectDSHDesktop(ctx)
	s, before := a.dshDesktopStatusWithRuntime(runtime, a.readConfiguration())
	operation.Before = before
	if connect && !s.CanConnect || !connect && !s.CanDisconnect {
		operation.After = operation.Before
		return s
	}
	if err := os.MkdirAll(filepath.Dir(a.dshRecordPath()), 0700); err != nil {
		return dshFailure(s, err)
	}
	unlock, err := localfile.Lock(a.dshRecordPath() + ".lock")
	if err != nil {
		return dshFailure(s, err)
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return dshFailure(s, err)
	}
	// Recheck after acquiring the operation lock; a second click may have waited.
	if connect {
		runtime = a.inspectDSHDesktop(ctx)
	}
	s, operation.Before = a.dshDesktopStatusWithRuntime(runtime, a.readConfiguration())
	if connect && !s.CanConnect || !connect && !s.CanDisconnect {
		operation.After = operation.Before
		return s
	}
	var source *workflowconnector.Installation
	if connect {
		if a.actualSelf != "" {
			if _, err := connectorlauncher.Publish(ctx, a.home, a.actualSelf); err != nil {
				return dshFailure(s, err)
			}
		}
		installed, err := workflowconnector.DSHRelease(ctx, a.home, a.diagnosticExecutable())
		if err != nil {
			return dshFailure(s, err)
		}
		source = &installed
	}
	r, err := a.dshRecord()
	if err != nil {
		return dshFailure(s, err)
	}
	r.Action = "connect"
	r.PendingDisconnect = !connect
	s.RetryAction = ""
	if !connect {
		r.Action = "disconnect"
		s.RetryAction = "disconnect"
	}
	// Keep retry direction across refreshes and process restarts, including
	// failures before the first profile can be changed.
	body, err := json.Marshal(r)
	if err != nil {
		return dshFailure(s, err)
	}
	if err := writeConfigFile(a.dshRecordPath(), body); err != nil {
		return dshFailure(s, err)
	}
	cli := runtime.cli
	if running, err := a.isDSHDesktopRunning(ctx, cli); err != nil {
		log.Printf("DSH process inspection: %v", err)
		s.State, s.Issue = agentintegration.Failed, dshIssue("process_inspection_failed", "")
		sanitizeDSHStatus(&s)
		return s
	} else if running {
		return agentintegration.RequireQuit(s, r.Action)
	}
	if !connect {
		globalPath := filepath.Join(dshHome(), "cordis.patch.yml")
		global, readErr := readYAMLDocument(globalPath)
		if readErr != nil {
			return dshFailure(s, readErr)
		}
		if findDSHEntry(global) != nil {
			unlock, lockErr := lockDSHPatch(ctx, globalPath)
			if lockErr != nil {
				return dshFailure(s, lockErr)
			}
			removeErr := removeDSHConfig(globalPath)
			unlock()
			if removeErr != nil {
				return dshFailure(s, removeErr)
			}
		}
	}
	var targets []*Adapter
	for _, p := range s.Profiles {
		target := a.forDSHProfile(p.Name, cli)
		for _, inspected := range runtime.inspection.Profiles {
			if inspected.Name == p.Name {
				target.dshMCPReady = inspected.Diagnostic == "" && inspected.MCPPath != "" && inspected.MCPVersion != ""
			}
		}
		if connect && p.State == agentintegration.Enabled && target.dshWorkflowConfigured(*source) {
			continue
		}
		targets = append(targets, target)
	}
	if connect {
		if len(targets) == 0 {
			return s
		}
		if _, err := a.bridge.Probe(ctx); err != nil {
			return dshFailure(s, fmt.Errorf("LazyMind MCP is unavailable: %w", err))
		}
	}
	for _, target := range targets {
		name := target.dshProfile()
		if err := target.checkDSHOwnership(); err != nil {
			r.Profiles[name] = err.Error()
			log.Printf("DSH %s integration: %v", name, err)
		} else if err := target.changeDSHProfile(ctx, source); err != nil {
			r.Profiles[name] = err.Error()
			log.Printf("DSH %s integration: %v", name, err)
		} else {
			if connect {
				r.Profiles[name] = ""
			} else {
				delete(r.Profiles, name)
			}
		}
		body, _ := json.Marshal(r)
		if err := writeConfigFile(a.dshRecordPath(), body); err != nil {
			s, _ = a.dshDesktopStatusWithRuntime(runtime, a.readConfiguration())
			return dshFailure(s, fmt.Errorf("save DSH installation result: %w", err))
		}
	}
	if connect {
		return a.verifyStatus(ctx, operation)
	}
	s, operation.After = a.dshDesktopStatusWithRuntime(runtime, a.readConfiguration())
	if s.State == agentintegration.Ready && s.Enabled != nil && !*s.Enabled && !s.CanDisconnect {
		r.PendingDisconnect = false
		body, err := json.Marshal(r)
		if err != nil {
			return dshFailure(s, err)
		}
		if err := writeConfigFile(a.dshRecordPath(), body); err != nil {
			return dshFailure(s, fmt.Errorf("save DSH disconnection result: %w", err))
		}
	}
	return s
}
