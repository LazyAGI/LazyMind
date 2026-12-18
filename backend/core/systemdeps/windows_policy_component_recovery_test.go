package systemdeps

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"
)

func TestFullInstallArtifactClusterDownloadAllowsManualRAG(t *testing.T) {
	f, env := freshManualRAGFixture(t)
	_, py := replacementInterpreter(t)
	cluster, zipData := replacementPayload(t, "cluster", "target", py)
	file := filepath.Join(env.ResourcesRoot, "config", "python-components.json")
	raw := fixtureJSON(t, pythonCatalog{SchemaVersion: 1, Platform: runtime.GOOS, Arch: runtime.GOARCH,
		Components: map[string]PythonComponent{"cluster": cluster, "rag": f.target}})
	writeMaintenanceFile(t, file, raw)
	t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
	t.Setenv("LAZYMIND_RUNTIME_ROOT", env.RuntimeRoot)
	t.Setenv("LAZYMIND_RUNTIME_RESOURCES_ROOT", env.ResourcesRoot)
	t.Setenv("LAZYMIND_RUNTIME_OWNER_TOKEN", "test-owner")
	t.Setenv("LAZYMIND_DESKTOP_APP_VERSION", "1.1.0")
	t.Setenv("LAZYMIND_PYTHON_COMPONENT_CATALOG", file)
	t.Setenv("LAZYMIND_FIXTURE_IDENTITY_FAIL", "1")
	t.Setenv("LAZYMIND_FIXTURE_ARTIFACT_ONLY", "1")
	writeMaintenanceFile(t, filepath.Join(env.RuntimeRoot, "state", "runtime-state.json"), fixtureJSON(t, map[string]string{
		"profile": "desktop", "ownerToken": "test-owner", "runtimeRoot": env.RuntimeRoot,
		"resourcesRoot": env.ResourcesRoot, "overallStatus": "ready"}))
	writeMaintenanceFile(t, filepath.Join(env.RuntimeRoot, "state", "cluster-install"), []byte("1.1.0"))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := env.ResolveComponentRelease(ctx); err != nil || !env.artifactOnly {
		t.Fatalf("unconfigured package: %v", err)
	}
	started, resume := make(chan struct{}), make(chan struct{})
	env.Client = &http.Client{Transport: maintenanceHTTP(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != cluster.URL {
			return nil, errors.New("unexpected component transfer")
		}
		select {
		case <-started:
			return nil, errors.New("duplicate transfer")
		default:
			close(started)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-resume:
		}
		return &http.Response{StatusCode: http.StatusOK, ContentLength: int64(len(zipData)),
			Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(zipData)), Request: req}, nil
	})}
	done := make(chan error, 1)
	go func() { done <- env.ReconcileSelectedPythonComponents(ctx, time.Second) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("recovery ended before transfer: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// Exercise the independent Core installation and the real HTTP writer
	// admission check while the background transport is still blocked.
	result, err := RunIndependentPythonComponent(ctx, env)
	t.Setenv("LAZYMIND_COMPONENT_MAINTENANCE_MANAGER", env.Python)
	t.Setenv("LAZYMIND_FIXTURE_MANAGER_RESULT", string(result))
	response := httptest.NewRecorder()
	InstallPythonComponent(response, httptest.NewRequest("POST", "/", strings.NewReader(`{"id":"rag"}`)))
	close(resume)
	if err != nil || response.Code != http.StatusOK {
		t.Errorf("manual RAG installation blocked: %s %v HTTP %d %s", result, err, response.Code, response.Body)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	got, err := readSelectedComponentUpdate(env.RuntimeRoot)
	if err != nil || got.Verified["cluster"] != cluster.Revision || got.Verified["rag"] != f.target.Revision {
		t.Fatalf("lost concurrent installation: %+v %v", got, err)
	}
}

func TestFullInstallClusterRecovery(t *testing.T) {
	f := newMaintenanceFixture(t, false)
	if err := os.Remove(f.intent); err != nil {
		t.Fatal(err)
	}
	_, python := replacementInterpreter(t)
	cluster, archive := replacementPayload(t, "cluster", "target", python)
	rag, _ := replacementPayload(t, "rag", "target", python)
	catalog := fixtureJSON(t, map[string]any{"schemaVersion": 1, "platform": runtime.GOOS, "arch": runtime.GOARCH,
		"runtimeBaseFingerprint": python.Base, "components": map[string]PythonComponent{"cluster": cluster, "rag": rag}})
	writeMaintenanceFile(t, filepath.Join(f.targetBundle, "config", "python-components.json"), catalog)
	env := f.environment(true)
	env.Python, env.UpdaterProtocol = python.Exe, 2
	env.InstalledVersion = "1.1.0"
	request := filepath.Join(f.runtimeRoot, "state", "cluster-install")
	writeMaintenanceFile(t, request, []byte("1.1.0"))
	writeMaintenanceFile(t, filepath.Join(f.targetBundle, "config", "update-format-v2.json"), []byte("{}"))
	if pending, err := HasPendingSelectedComponentWork(f.runtimeRoot, f.targetBundle); err != nil || !pending {
		t.Fatalf("first launch did not schedule cluster: pending=%v err=%v", pending, err)
	}
	requests := 0
	env.Client = &http.Client{Transport: maintenanceHTTP(func(req *http.Request) (*http.Response, error) {
		requests++
		if req.URL.String() != cluster.URL {
			t.Errorf("unexpected download: %s", req.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, ContentLength: int64(len(archive)),
			Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(archive)), Request: req}, nil
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	t.Setenv("LAZYMIND_RUNTIME_OWNER_TOKEN", "desktop-owner")
	statePath := filepath.Join(f.runtimeRoot, "state", "runtime-state.json")
	state := map[string]string{"profile": "desktop", "ownerToken": "desktop-owner",
		"runtimeRoot": f.runtimeRoot, "resourcesRoot": f.targetBundle, "overallStatus": "starting"}
	writeMaintenanceFile(t, statePath, fixtureJSON(t, state))
	if err := env.ReconcileSelectedPythonComponents(ctx, time.Second); err == nil || requests != 0 {
		t.Fatal("cluster must wait for the desktop to be ready")
	}
	state["overallStatus"] = "ready"
	writeMaintenanceFile(t, statePath, fixtureJSON(t, state))
	if err := env.ReconcileSelectedPythonComponents(ctx, time.Second); err != nil {
		t.Fatal(err)
	}
	got, err := readSelectedComponentUpdate(f.runtimeRoot)
	if err != nil || !slices.Equal(got.Wanted, []string{"cluster"}) || got.Verified["cluster"] != cluster.Revision || requests != 1 {
		t.Fatalf("expected only verified cluster, got %+v, downloads=%d, err=%v", got, requests, err)
	}
	if _, err := os.Stat(request); !os.IsNotExist(err) {
		t.Fatal("request survived successful registration")
	}
	if pending, err := HasPendingSelectedComponentWork(f.runtimeRoot, f.targetBundle); err != nil || pending {
		t.Fatalf("ordinary restart scheduled another download: pending=%v err=%v", pending, err)
	}
	// A second full installer should neither replace a verified selection nor download it again.
	writeMaintenanceFile(t, request, []byte(env.InstalledVersion))
	if err := env.ReconcileSelectedPythonComponents(ctx, time.Second); err != nil || requests != 1 {
		t.Fatalf("reinstalled an existing component: %v, downloads=%d", err, requests)
	}
}

func TestFullInstallClusterPreservesRAGAndUpdateState(t *testing.T) {
	f := newMaintenanceFixture(t, false)
	env := f.environment(true)
	env.UpdaterProtocol, env.InstalledVersion = 2, "1.1.0"
	writeMaintenanceFile(t, filepath.Join(f.targetBundle, "config", "update-format-v2.json"), []byte("{}"))
	_, python := replacementInterpreter(t)
	cluster, _ := replacementPayload(t, "cluster", "target", python)
	rag, _ := replacementPayload(t, "rag", "target", python)
	catalog := fixtureJSON(t, map[string]any{"schemaVersion": 1, "platform": runtime.GOOS, "arch": runtime.GOARCH,
		"runtimeBaseFingerprint": python.Base, "components": map[string]PythonComponent{"cluster": cluster, "rag": rag}})
	writeMaintenanceFile(t, filepath.Join(f.targetBundle, "config", "python-components.json"), catalog)
	hash := sha256.Sum256(catalog)
	prior := selectedComponentUpdate{ReleaseID: env.ReleaseID, CatalogSHA256: hex.EncodeToString(hash[:]),
		TransactionID: strings.Repeat("a", 32), Wanted: []string{"rag"}, Verified: map[string]string{"rag": rag.Revision},
		SourceRevisions: map[string]string{"rag": f.source.Revision}}
	if err := prior.save(f.runtimeRoot); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LAZYMIND_RUNTIME_OWNER_TOKEN", "desktop-owner")
	writeMaintenanceFile(t, filepath.Join(f.runtimeRoot, "state", "runtime-state.json"), fixtureJSON(t, map[string]string{
		"profile": "desktop", "ownerToken": "desktop-owner", "runtimeRoot": f.runtimeRoot,
		"resourcesRoot": f.targetBundle, "overallStatus": "ready"}))
	request := filepath.Join(f.runtimeRoot, "state", "cluster-install")
	version := func() string { return clusterInstallVersion(f.runtimeRoot) }
	register := func() error { return env.registerClusterInstall(t.Context(), version()) }
	check := func(ids ...string) {
		t.Helper()
		got, err := readSelectedComponentUpdate(f.runtimeRoot)
		if err != nil || !got.sameRelease(prior) || !slices.Equal(got.Wanted, ids) ||
			got.Verified["rag"] != rag.Revision || got.SourceRevisions["rag"] != f.source.Revision || len(got.Verified) != 1 {
			t.Fatalf("unexpected selection %+v, err=%v", got, err)
		}
	}
	writeMaintenanceFile(t, request, []byte("1.0.0"))
	if err := register(); err != nil || version() != "" {
		t.Fatalf("stale request survived an upgrade: %v", err)
	}
	check("rag")
	writeMaintenanceFile(t, request, []byte(env.InstalledVersion))
	if err := register(); err == nil || version() == "" {
		t.Fatal("active update did not block selection")
	}
	check("rag")
	if err := os.Remove(f.intent); err != nil {
		t.Fatal(err)
	}
	writer, err := acquireComponentWriter(f.runtimeRoot)
	if err != nil {
		t.Fatal(err)
	}
	err = register()
	releaseComponentLock(writer)
	if err == nil || version() == "" {
		t.Fatal("concurrent manual install did not retain the background request")
	}
	check("rag")
	if err := register(); err != nil {
		t.Fatal(err)
	}
	check("cluster", "rag")
}

// Core receives the catalog digest from the already accepted desktop update.
// The fixture supplies that handoff and uses the real deferred selection,
// background worker, ZIP verification, and target interpreter from there.
func TestWindowsPolicyComponentRecoveryReplacesCorruptSelectedRevision(t *testing.T) {
	t.Run("invalid ready marker", func(t *testing.T) { checkWindowsPolicyComponentRecovery(t, false) })
	t.Run("verified revision with broken module", func(t *testing.T) { checkWindowsPolicyComponentRecovery(t, true) })
}

func checkWindowsPolicyComponentRecovery(t *testing.T, breakVerifiedModule bool) {
	t.Helper()
	_, targetPython := replacementInterpreter(t)
	f := newMaintenanceFixture(t, false)
	ids := []string{"cluster", "rag"}
	sources := map[string]PythonComponent{"rag": f.source}
	cluster, _ := replacementPayload(t, "cluster", "A", targetPython)
	sources["cluster"] = cluster
	writeFixtureComponent(t, f.runtimeRoot, cluster)
	if err := savePythonDescriptor(f.runtimeRoot, cluster); err != nil {
		t.Fatal(err)
	}
	targets := map[string]PythonComponent{}
	updates := map[string]map[string]PythonComponent{}
	archives := map[string][]byte{}
	damagedArchives := map[string][]byte{}
	for _, id := range ids {
		target, archive := replacementPayload(t, id, "B", targetPython)
		targets[id], archives[target.URL] = target, archive
		// Change the first local header's modification time. The ZIP stays
		// readable and the response size stays valid, but the approved hash differs.
		damaged := bytes.Clone(archive)
		damaged[10] ^= 1
		if _, err := zip.NewReader(bytes.NewReader(damaged), int64(len(damaged))); err != nil {
			t.Fatalf("damaged transport fixture is not a valid ZIP: %v", err)
		}
		damagedArchives[target.URL] = damaged
		updates[id] = map[string]PythonComponent{"source": sources[id], "target": target}
		if !breakVerifiedModule {
			// An interrupted attempt left B's exact revision directory unusable.
			writeFixtureComponent(t, f.runtimeRoot, target)
			writeMaintenanceFile(t, filepath.Join(pythonComponentDir(f.runtimeRoot, target), ".ready"), []byte("corrupt-ready"))
		}
	}
	catalog := fixtureJSON(t, map[string]any{"schemaVersion": 1, "platform": runtime.GOOS, "arch": runtime.GOARCH,
		"runtimeBaseFingerprint": targetPython.Base, "components": targets})
	hash := sha256.Sum256(catalog)
	acceptedCatalog := hex.EncodeToString(hash[:])
	f.record["componentsSHA256"], f.record["componentsSize"] = acceptedCatalog, len(catalog)
	f.record["componentUpdates"], f.record["wantedComponents"] = updates, ids
	delete(f.record, "sourceComponent")
	delete(f.record, "targetComponent")
	f.record["phase"] = "installing"
	f.record["installationRoot"] = f.targetBundle
	f.record["scope"].(map[string]any)["installation"] = f.targetBundle
	f.save(t)
	writeMaintenanceFile(t, f.record["componentsPath"].(string), catalog)
	writeMaintenanceFile(t, filepath.Join(f.targetBundle, "config", "python-components.json"), catalog)
	corePath := f.record["sourceStorage"].(map[string]any)["databases"].(map[string]string)["core"]
	oldData := recordWindowsComponentRecoveryKnowledge(t, corePath)
	retained := sources["rag"]
	if !breakVerifiedModule {
		revision := sha256.Sum256([]byte("previous pending release"))
		retained.Revision, retained.Tag = hex.EncodeToString(revision[:]), hex.EncodeToString(revision[:])
		writeFixtureComponent(t, f.runtimeRoot, retained)
		if err := savePythonDescriptor(f.runtimeRoot, retained); err != nil {
			t.Fatal(err)
		}
		previous := selectedComponentUpdate{ReleaseID: f.record["sourceReleaseId"].(string),
			CatalogSHA256: acceptedCatalog, TransactionID: strings.Repeat("5", 32), Wanted: ids,
			SourceRevisions: map[string]string{"rag": retained.Revision}}
		if err := previous.save(f.runtimeRoot); err != nil {
			t.Fatal(err)
		}
	}
	checkRetained := func() {
		t.Helper()
		if raw, err := os.ReadFile(corePath); err != nil || !bytes.Equal(oldData, raw) {
			t.Fatalf("component recovery changed the original SQLite data: %v", err)
		}
		for _, old := range sources {
			if err := readMaintenanceSelection(f.runtimeRoot, old); err != nil {
				t.Fatalf("component recovery lost the source %s payload or receipt: %v", old.ID, err)
			}
		}
		selected, err := readSelectedComponentUpdate(f.runtimeRoot)
		if err != nil || !slices.Equal(selected.Wanted, ids) || selected.CatalogSHA256 != acceptedCatalog ||
			selected.TransactionID != f.record["transactionId"].(string) || selected.ReleaseID != f.record["targetReleaseId"].(string) {
			t.Fatalf("component recovery lost the accepted selection: %+v, %v", selected, err)
		}
		for id, old := range sources {
			if selected.SourceRevisions[id] != old.Revision {
				t.Fatalf("component recovery lost the source %s revision: %+v", id, selected.SourceRevisions)
			}
		}
		if !breakVerifiedModule && (!slices.Contains(selected.RetiredRevisions["rag"], retained.Revision) ||
			readMaintenanceSelection(f.runtimeRoot, retained) != nil) {
			t.Fatal("a pending intermediate update dropped its retained predecessor")
		}
	}
	f.client.Transport = maintenanceHTTP(func(*http.Request) (*http.Response, error) {
		t.Error("deferred selection must not download during application activation")
		return nil, io.ErrUnexpectedEOF
	})
	f.run(t, "defer", "deferred", "", true)
	if err := os.Remove(f.intent); err != nil {
		t.Fatal(err)
	}
	checkRetained()
	read := func(path string) []byte {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	start := func(downloads []string, bad bool, requests chan<- string, deadline time.Duration) (context.CancelFunc, <-chan error) {
		env := f.environment(true)
		env.Python = targetPython.Exe
		env.Client = &http.Client{Transport: maintenanceHTTP(func(req *http.Request) (*http.Response, error) {
			payload, ok := archives[req.URL.String()]
			if !ok || !slices.ContainsFunc(downloads, func(id string) bool { return targets[id].URL == req.URL.String() }) {
				t.Errorf("worker requested an asset outside the accepted catalog: %s", req.URL)
				return nil, io.ErrUnexpectedEOF
			}
			if bad {
				payload = damagedArchives[req.URL.String()]
				select {
				case requests <- req.URL.String():
				case <-req.Context().Done():
					return nil, req.Context().Err()
				}
			}
			return &http.Response{StatusCode: http.StatusOK, ContentLength: int64(len(payload)), Header: make(http.Header),
				Request: req, Body: io.NopCloser(bytes.NewReader(payload))}, nil
		})}
		ctx, cancel := context.WithTimeout(t.Context(), deadline)
		done := make(chan error, 1)
		go func() { done <- env.ReconcileSelectedPythonComponents(ctx, 20*time.Millisecond) }()
		return cancel, done
	}
	checkVerified := func() {
		t.Helper()
		selected, err := readSelectedComponentUpdate(f.runtimeRoot)
		if err != nil {
			t.Fatal(err)
		}
		for _, target := range targets {
			if err := readMaintenanceSelection(f.runtimeRoot, target); err != nil || selected.Verified[target.ID] != target.Revision {
				t.Fatalf("verified %s revision was not durably installed: %v", target.ID, err)
			}
		}
	}
	downloads := ids
	var originalModule []byte
	var modulePath string
	if breakVerifiedModule {
		cancel, done := start(ids, false, nil, 4*time.Second)
		defer cancel()
		if err := <-done; err != nil {
			t.Fatalf("could not establish the originally verified Python modules: %v", err)
		}
		checkVerified()
		if pending, err := HasPendingSelectedComponentWork(f.runtimeRoot, f.targetBundle); err != nil || pending {
			t.Fatalf("healthy verified components unexpectedly require replacement: pending=%v err=%v", pending, err)
		}
		rag := targets["rag"]
		dir := pythonComponentDir(f.runtimeRoot, rag)
		modulePath = filepath.Join(dir, "site-packages", "pymilvus", "__init__.py")
		originalModule = read(modulePath)
		evidence := map[string][]byte{}
		for _, path := range []string{filepath.Join(dir, ".ready"), filepath.Join(dir, "bundle-manifest.json"), pythonDescriptorPath(f.runtimeRoot, rag), selectionFile(f.runtimeRoot)} {
			evidence[path] = read(path)
		}
		writeMaintenanceFile(t, modulePath, []byte("def broken_python_module(\n"))
		for path, expected := range evidence {
			if !bytes.Equal(expected, read(path)) {
				t.Fatalf("the fixture changed valid verification metadata: %s", path)
			}
		}
		downloads = []string{"rag"}
	}
	if pending, err := HasPendingSelectedComponentWork(f.runtimeRoot, f.targetBundle); err != nil || !pending {
		t.Errorf("startup preflight did not schedule the damaged selected revision: pending=%v err=%v", pending, err)
	}
	selectedBefore := read(selectionFile(f.runtimeRoot))
	// Require a second request per component so the worker has rejected the
	// first response, rather than merely being cancelled during its download.
	requests := make(chan string)
	cancel, done := start(downloads, true, requests, 2*time.Second)
	defer cancel()
	attempts := map[string]int{}
	finished := false
	for !finished && slices.ContainsFunc(downloads, func(id string) bool { return attempts[targets[id].URL] < 2 }) {
		select {
		case url := <-requests:
			attempts[url]++
		case err := <-done:
			t.Errorf("corrupt local revisions prevented component retries: attempts=%v err=%v", attempts, err)
			finished = true
		}
	}
	cancel()
	if !finished {
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("damaged remote bytes ended recovery instead of leaving a retry: %v", err)
		}
	}
	checkRetained()
	if breakVerifiedModule {
		if pending, err := HasPendingSelectedComponentWork(f.runtimeRoot, f.targetBundle); err != nil || !pending {
			t.Errorf("startup preflight lost the retry after a damaged response: pending=%v err=%v", pending, err)
		}
		if raw, err := os.ReadFile(modulePath); err == nil && !bytes.Equal(raw, []byte("def broken_python_module(\n")) {
			t.Fatal("unverified transport changed the active module contents")
		} else if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := readMaintenanceSelection(f.runtimeRoot, targets["cluster"]); err != nil {
			t.Fatalf("RAG repair changed the healthy Cluster selection: %v", err)
		}
	} else {
		if !bytes.Equal(selectedBefore, read(selectionFile(f.runtimeRoot))) {
			t.Fatal("damaged remote bytes changed the durable selection")
		}
		for _, target := range targets {
			if pythonComponentInstalled(f.runtimeRoot, target) || readMaintenanceSelection(f.runtimeRoot, target) == nil {
				t.Fatalf("damaged %s bytes became ready or selected", target.ID)
			}
		}
	}

	// Reopen the same selection after the source for the pinned ZIP recovers.
	cancel, done = start(downloads, false, nil, 4*time.Second)
	defer cancel()
	if err := <-done; err != nil {
		t.Fatalf("valid pinned archives did not restore both selected revisions: %v", err)
	}
	checkRetained()
	checkVerified()
	if breakVerifiedModule && !bytes.Equal(originalModule, read(modulePath)) {
		t.Fatal("valid pinned ZIP did not restore the damaged module bytes")
	}
	for _, target := range targets {
		checkReplacementImport(t, targetPython, filepath.Join(pythonComponentDir(f.runtimeRoot, target), "site-packages"), target.ID, "B", true)
	}
	if !breakVerifiedModule {
		// A successful idle restart has loaded only RAG's new overlay.
		t.Setenv("LAZYMIND_PYTHON_COMPONENT_PATHS", filepath.Join(pythonComponentDir(f.runtimeRoot, targets["rag"]), "site-packages"))
		t.Setenv("LAZYMIND_RUNTIME_OWNER_TOKEN", "new-core")
		state := map[string]string{"profile": "desktop", "ownerToken": "new-core",
			"runtimeRoot": f.runtimeRoot, "resourcesRoot": f.targetBundle, "overallStatus": "starting"}
		statePath := filepath.Join(f.runtimeRoot, "state", "runtime-state.json")
		writeMaintenanceFile(t, statePath, fixtureJSON(t, state))
		f.save(t)
		env := f.environment(true)
		if err := env.ReconcileSelectedPythonComponents(t.Context(), time.Second); err == nil {
			t.Fatal("cleanup ignored the active App recovery record")
		}
		checkRetained()
		if err := os.Remove(f.intent); err != nil {
			t.Fatal(err)
		}
		if err := env.ReconcileSelectedPythonComponents(t.Context(), time.Second); err == nil {
			t.Fatal("cleanup started before the full runtime reached ready")
		}
		checkRetained()
		state["overallStatus"] = "ready"
		writeMaintenanceFile(t, statePath, fixtureJSON(t, state))
		if err := env.ReconcileSelectedPythonComponents(t.Context(), time.Second); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(pythonComponentDir(f.runtimeRoot, sources["rag"])); !os.IsNotExist(err) {
			t.Fatalf("retired RAG overlay still exists: %v", err)
		}
		if _, err := os.Stat(pythonComponentDir(f.runtimeRoot, retained)); !os.IsNotExist(err) {
			t.Fatalf("retained predecessor overlay still exists: %v", err)
		}
		if err := readMaintenanceSelection(f.runtimeRoot, sources["cluster"]); err != nil {
			t.Fatalf("Cluster's old overlay was released before its cutover: %v", err)
		}
		if !bytes.Equal(oldData, read(corePath)) {
			t.Fatal("retiring RAG touched the knowledge database")
		}
	}
}

func recordWindowsComponentRecoveryKnowledge(t *testing.T, filename string) []byte {
	t.Helper()
	if err := os.Remove(filename); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE fixture_knowledge (id TEXT PRIMARY KEY, contents TEXT NOT NULL);
		INSERT INTO fixture_knowledge VALUES ('old-kb', 'Existing knowledge base contents')`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	var contents string
	if err := db.QueryRow(`SELECT contents FROM fixture_knowledge WHERE id = 'old-kb'`).Scan(&contents); err != nil || contents != "Existing knowledge base contents" {
		_ = db.Close()
		t.Fatalf("create old knowledge base fixture: %q, %v", contents, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestSelectedComponentsReuseRepackedRevisionOffline(t *testing.T) {
	_, python := replacementInterpreter(t)
	f := newMaintenanceFixture(t, false)
	targets := map[string]PythonComponent{}
	updates := map[string]map[string]PythonComponent{}
	wanted := []string{"cluster", "rag"}
	for _, id := range wanted {
		old, archive := replacementPayload(t, id, "same", python)
		name := filepath.Join(t.TempDir(), old.Filename)
		writeMaintenanceFile(t, name, archive)
		extract := t.TempDir()
		if err := extractPythonComponent(t.Context(), name, extract, old.UnpackedBytes); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{}
		reader, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range reader.File {
			if file, ok := strings.CutPrefix(item.Name, "site-packages/"); ok {
				data, err := os.ReadFile(filepath.Join(extract, filepath.FromSlash(item.Name)))
				if err != nil {
					t.Fatal(err)
				}
				sum := sha256.Sum256(data)
				files[file] = hex.EncodeToString(sum[:])
			}
		}
		manifest := map[string]any{"schemaVersion": 1, "id": id, "platform": old.Platform, "arch": old.Arch,
			"pythonAbi": old.PythonABI, "baseFingerprint": old.BaseFingerprint, "packages": old.Packages}
		if old.Platform == "darwin" {
			manifest["signingMode"] = "developer-id"
		}
		revision := sha256.Sum256(append(fixtureJSON(t, map[string]any{"manifest": manifest, "files": files}), '\n'))
		old.Revision = hex.EncodeToString(revision[:])
		manifest["revision"] = old.Revision
		dir := pythonComponentDir(f.runtimeRoot, old)
		if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(extract, dir); err != nil {
			t.Fatal(err)
		}
		writeMaintenanceFile(t, filepath.Join(dir, "bundle-manifest.json"), fixtureJSON(t, manifest))
		writeMaintenanceFile(t, filepath.Join(dir, ".ready"), []byte(old.SHA256+"\n"))
		if id == "rag" {
			if err := writeSelectedComponentContent(dir, old); err != nil {
				t.Fatal(err)
			}
		}
		if err := savePythonDescriptor(f.runtimeRoot, old); err != nil {
			t.Fatal(err)
		}
		next := old
		next.Filename = "repack-" + old.Filename
		next.URL = "https://huggingface.co/fixture/resolve/main/repack/" + next.Filename
		next.SHA256 = hex.EncodeToString(bytes.Repeat([]byte{0xd2}, sha256.Size))
		targets[id] = next
		updates[id] = map[string]PythonComponent{"source": old, "target": next}
	}
	catalog := fixtureJSON(t, map[string]any{"schemaVersion": 1, "platform": runtime.GOOS, "arch": runtime.GOARCH,
		"runtimeBaseFingerprint": python.Base, "components": targets})
	digest := sha256.Sum256(catalog)
	writeMaintenanceFile(t, filepath.Join(f.targetBundle, "config", "python-components.json"), catalog)
	f.record["componentsSHA256"], f.record["componentsSize"] = hex.EncodeToString(digest[:]), len(catalog)
	f.record["componentUpdates"], f.record["wantedComponents"] = updates, wanted
	delete(f.record, "sourceComponent")
	delete(f.record, "targetComponent")
	f.record["phase"] = "installing"
	f.record["installationRoot"] = f.targetBundle
	f.record["scope"].(map[string]any)["installation"] = f.targetBundle
	f.save(t)
	writeMaintenanceFile(t, f.record["componentsPath"].(string), catalog)
	env := f.environment(true)
	env.Python = python.Exe
	env.Client = &http.Client{Transport: maintenanceHTTP(func(req *http.Request) (*http.Response, error) {
		t.Errorf("unchanged revision downloaded %s", req.URL)
		return nil, errors.New("offline")
	})}
	f.client = env.Client
	f.run(t, "defer", "deferred", "", true)
	want, err := readSelectedComponentUpdate(env.RuntimeRoot)
	if err != nil {
		t.Fatal(err)
	}
	for id, target := range targets {
		if want.Verified[id] != target.Revision {
			t.Fatalf("%s was left pending despite a matching local revision", id)
		}
	}
	cache := filepath.Join(pythonComponentDir(env.RuntimeRoot, targets["cluster"]), "site-packages", "umap", "__pycache__", "unverified.pyc")
	writeMaintenanceFile(t, cache, []byte("unverified executable cache"))
	if err := os.Remove(selectionFile(env.RuntimeRoot)); err != nil {
		t.Fatal(err)
	}
	f.run(t, "defer", "deferred", "", true)
	want, err = readSelectedComponentUpdate(env.RuntimeRoot)
	if err != nil || want.Verified["cluster"] != "" || want.Verified["rag"] != targets["rag"].Revision {
		t.Fatalf("unverified cache was admitted to startup or blocked RAG: %+v %v", want.Verified, err)
	}
	if err := os.Remove(cache); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.intent); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if err := env.ReconcileSelectedPythonComponents(ctx, time.Second); err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		if err := readMaintenanceSelection(env.RuntimeRoot, target); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSelectedComponentsRepairDamagedBytecode(t *testing.T) {
	_, python := replacementInterpreter(t)
	target, archive := replacementPayload(t, "cluster", "target", python)
	for _, status := range []string{"pending", "previously verified", "explicit override"} {
		t.Run(status, func(t *testing.T) {
			f := newMaintenanceFixture(t, false)
			if err := os.Remove(f.intent); err != nil {
				t.Fatal(err)
			}
			local, localArchive := target, archive
			if status == "explicit override" {
				local, localArchive = replacementPayload(t, "cluster", "explicit", python)
				local.Tag, local.CatalogURL = target.Tag, target.CatalogURL
			}
			payload := filepath.Join(t.TempDir(), local.Filename)
			writeMaintenanceFile(t, payload, localArchive)
			dir := pythonComponentDir(f.runtimeRoot, local)
			if err := extractPythonComponent(t.Context(), payload, dir, local.UnpackedBytes); err != nil {
				t.Fatal(err)
			}
			writeMaintenanceFile(t, filepath.Join(dir, ".ready"), []byte(local.SHA256+"\n"))
			if err := writeSelectedComponentContent(dir, local); err != nil {
				t.Fatal(err)
			}
			if err := savePythonDescriptor(f.runtimeRoot, local); err != nil {
				t.Fatal(err)
			}
			site := filepath.Join(dir, "site-packages")
			const corrupt = `import pathlib, py_compile, sys
source = pathlib.Path(sys.argv[1])
path = pathlib.Path(py_compile.compile(str(source), doraise=True))
path.write_bytes(path.read_bytes()[:17])
`
			if out, err := exec.CommandContext(t.Context(), python.Exe, "-I", "-B", "-c", corrupt, filepath.Join(site, "umap", "lazy_helper.py")).CombinedOutput(); err != nil {
				t.Fatalf("create damaged bytecode fixture: %v %s", err, out)
			}
			const importHelper = `import sys
sys.path.insert(0, sys.argv[1])
from umap.lazy_helper import VALUE
assert VALUE == 7
`
			if out, err := exec.CommandContext(t.Context(), python.Exe, "-I", "-B", "-c", importHelper, site).CombinedOutput(); err == nil || !bytes.Contains(out, []byte("EOFError")) {
				t.Fatalf("fixture did not expose the damaged cache: %v %s", err, out)
			}
			catalog := fixtureJSON(t, map[string]any{"schemaVersion": 1, "platform": runtime.GOOS, "arch": runtime.GOARCH,
				"runtimeBaseFingerprint": python.Base, "components": map[string]PythonComponent{target.ID: target}})
			digest := sha256.Sum256(catalog)
			writeMaintenanceFile(t, filepath.Join(f.targetBundle, "config", "python-components.json"), catalog)
			env := f.environment(true)
			env.Python = python.Exe
			want := selectedComponentUpdate{ReleaseID: env.ReleaseID, CatalogSHA256: hex.EncodeToString(digest[:]),
				TransactionID: f.record["transactionId"].(string), Wanted: []string{target.ID}}
			if status != "pending" {
				want.Verified = map[string]string{local.ID: local.Revision}
			}
			if err := want.save(f.runtimeRoot); err != nil {
				t.Fatal(err)
			}
			if pending, err := HasPendingSelectedComponentWork(f.runtimeRoot, f.targetBundle); err != nil || !pending {
				t.Errorf("startup preflight overlooked the damaged cache: pending=%v err=%v", pending, err)
			}
			requests := 0
			env.Client = &http.Client{Transport: maintenanceHTTP(func(req *http.Request) (*http.Response, error) {
				requests++
				if req.URL.String() != target.URL {
					t.Errorf("unexpected repair URL: %s", req.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, ContentLength: int64(len(archive)),
					Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(archive)), Request: req}, nil
			})}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := env.ReconcileSelectedPythonComponents(ctx, time.Second); err != nil {
				t.Fatal(err)
			}
			if requests != 1 {
				t.Errorf("damaged bytecode should trigger one verified replacement, got %d downloads", requests)
			}
			installed, err := readSelectedComponentUpdate(f.runtimeRoot)
			if err != nil || installed.Verified[target.ID] != target.Revision {
				t.Fatalf("bound target was not selected: %+v %v", installed.Verified, err)
			}
			targetSite := filepath.Join(pythonComponentDir(f.runtimeRoot, target), "site-packages")
			if out, err := exec.CommandContext(t.Context(), python.Exe, "-I", "-B", "-c", importHelper, targetSite).CombinedOutput(); err != nil {
				t.Fatalf("selected overlay still fails when loading the unprobed module: %v %s", err, out)
			}
			if pending, err := HasPendingSelectedComponentWork(f.runtimeRoot, f.targetBundle); err != nil || pending {
				t.Fatalf("verified repair still schedules work: pending=%v err=%v", pending, err)
			}
		})
	}
}
