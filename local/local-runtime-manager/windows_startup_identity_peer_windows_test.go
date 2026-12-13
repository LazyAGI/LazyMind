//go:build windows && !lazymind_unsigned_test

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"golang.org/x/sys/windows"
)

const winPeerFixture = "LAZYMIND_TEST_WIN_IDENTITY_ROOT"
const winPeerObserver = "LAZYMIND_TEST_WIN_IDENTITY_OBSERVER"

// Geometry of a packaged install without launching product services. Copies
// (not hard links) of the test executable give manager and helper distinct
// filesystem identities. Only the fixture helper's configuration is supplied;
// it uses the product's signed manifest verifier on the real installed files.
func winPeerPaths(root string) RuntimePaths {
	resources := filepath.Join(root, "app", "resources", "runtime")
	data := filepath.Join(root, "data")
	return RuntimePaths{ResourcesRoot: resources, RuntimeRoot: data, StateDir: filepath.Join(data, "state"), RunDir: filepath.Join(data, "run"), BinDir: filepath.Join(resources, "bin")}
}

func makeWinPeerFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	paths := winPeerPaths(root)
	app := filepath.Join(root, "app")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	requireOwnerFixture(t, err)
	cfg := pythonPayloadIdentityConfig("windows-policy", pub)
	replacementFile(t, filepath.Join(root, "helper-config.json"), replacementJSON(t, cfg))
	self, err := os.Executable()
	requireOwnerFixture(t, err)
	image, err := os.ReadFile(self)
	requireOwnerFixture(t, err)
	var files []map[string]any
	for _, name := range []string{"LazyMind.exe", "LazyMindApp.exe", "resources/app.asar", "resources/runtime/config/python-components.json",
		"resources/runtime/bin/lazymind-update-helper.exe", "resources/runtime/bin/local-runtime-manager.exe"} {
		body := []byte(name)
		if strings.HasPrefix(name, "resources/runtime/bin/") {
			body = image
		}
		replacementFile(t, filepath.Join(app, filepath.FromSlash(name)), body)
		files = append(files, map[string]any{"path": name, "size": len(body), "sha256": hexDigest(body)})
	}
	payload := replacementJSON(t, map[string]any{"schemaVersion": 1, "kind": "windows-installed-manifest", "releaseId": cfg.ReleaseID, "version": cfg.Version, "platform": cfg.Platform, "arch": cfg.Arch, "trustDomain": cfg.TrustDomain, "audience": cfg.Audience, "channel": cfg.Channel, "files": files})
	raw := replacementJSON(t, map[string]any{"keyId": "fixture", "payload": payload, "signature": ed25519.Sign(priv, payload)})
	manifest := filepath.Join(app, "resources", "installed-manifest.json")
	replacementFile(t, manifest, raw)
	for _, dir := range []string{paths.RuntimeRoot, paths.StateDir, paths.RunDir} {
		requireOwnerFixture(t, os.MkdirAll(dir, 0700))
	}
	actor, err := update.CurrentProcessIdentity()
	requireOwnerFixture(t, err)
	dbs := map[string]string{}
	for _, name := range []string{"core", "auth", "lazyllm", "segments", "channel", "scan", "core-state", "auth-state", "scan-state"} {
		dbs[name] = filepath.Join(paths.RuntimeRoot, name+".db")
	}
	r := update.NativeRecord{Version: 2, Mode: cfg.Mode, Phase: "activated", TargetActor: &actor, WindowsInstallVerified: true, TransactionID: strings.Repeat("1", 32), Owner: "fixture-owner",
		SourceReleaseID: "earlier", SourceVersion: "0.9.0", TargetReleaseID: cfg.ReleaseID, TargetVersion: cfg.Version,
		Platform: cfg.Platform, Arch: cfg.Arch, TrustDomain: cfg.TrustDomain, Audience: cfg.Audience, Channel: cfg.Channel, SigningIdentity: cfg.SigningIdentity,
		InstallationRoot: paths.ResourcesRoot, RuntimeRoot: paths.RuntimeRoot, Scope: update.UpdateScope{Installation: paths.ResourcesRoot, DataRoots: []string{paths.RuntimeRoot}},
		SourceStorage:     update.NativeStorage{Version: 2, Databases: dbs, SegmentStore: "SQLiteStore", VectorEngine: "milvus-lite", VectorPath: filepath.Join(paths.RuntimeRoot, "vector")},
		SourceDataProfile: "same", TargetDataProfile: "same", ComponentMode: "absent", ExpectedPeers: []string{"core"},
		InstalledManifestPath: manifest, InstalledManifestSize: int64(len(raw)), InstalledManifestSHA256: hexDigest(raw), PolicyDigest: hexDigest([]byte("policy")),
		PackagePath: filepath.Join(root, "package.exe"), PackageSize: 5, PackageSHA256: hexDigest([]byte("dummy")),
		ComponentsPath: filepath.Join(paths.ResourcesRoot, "config", "python-components.json"), ComponentsSize: 5, ComponentsSHA256: hexDigest([]byte("dummy"))}
	replacementFile(t, update.NativeRecordPath(filepath.Join(root, "updater")), replacementJSON(t, r))
	return root
}

// Report actual verifier entry, including its parent and real argv. The
// observer may hold this process before verification or release it immediately.
type winPeerVerification struct {
	PID, Parent int
	Args        []string
}

func winPeerVerify(root string) error {
	event := winPeerVerification{os.Getpid(), os.Getppid(), os.Args[1:]}
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	res, err := (&http.Client{Timeout: nativeIdentityTimeout}).Post(os.Getenv(winPeerObserver), "application/json", bytes.NewReader(data))
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("verifier observation: %s", res.Status)
	}
	var cfg update.Config
	config, err := os.ReadFile(filepath.Join(root, "helper-config.json"))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(config, &cfg); err != nil {
		return err
	}
	app := filepath.Join(root, "app")
	raw, err := os.ReadFile(filepath.Join(app, "resources", "installed-manifest.json"))
	if err != nil {
		return err
	}
	if len(os.Args) > 3 || len(os.Args) == 3 && os.Args[2] != hexDigest(raw) {
		return errors.New("incorrect independent manifest argument")
	}
	if err := update.VerifyWindowsInstalledManifest(context.Background(), app, raw, cfg, nil); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"status": "enabled", "config": cfg})
}

func init() {
	root := os.Getenv(winPeerFixture)
	if root == "" || len(os.Args) < 2 {
		return
	}
	var err error
	switch os.Args[1] {
	case "verify-identity":
		err = winPeerVerify(root)
	case "win-peer-service", "win-peer-raw", "win-peer-roundtrip":
		resolveRuntimeRecoveryRoot = func() (string, error) { return filepath.Join(root, "updater"), nil }
		err = runWinIdentityChild(root, os.Args[1:])
	default:
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runWinIdentityChild(root string, args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if args[0] == "win-peer-roundtrip" {
		c, err := dialIdentityPeer(ctx, args[1])
		if err != nil {
			return err
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(8 * time.Second))
		parent, err := update.IdentifyProcess(os.Getppid())
		if err != nil {
			return err
		}
		if err := checkWinKernelPeer(c, parent, args[2]); err != nil {
			return err
		}
		if _, err := c.Write([]byte{1}); err != nil {
			return err
		}
		var ack [1]byte
		_, err = io.ReadFull(c, ack[:])
		return err
	}
	r, err := update.ReadNativeRecord(filepath.Join(root, "updater"))
	if err != nil || r == nil {
		return fmt.Errorf("read fixture transaction: %v", err)
	}
	if args[0] == "win-peer-raw" {
		var locator startupIdentityLocator
		if err := json.Unmarshal([]byte(os.Getenv(startupIdentityEnv)), &locator); err != nil {
			return err
		}
		conn, err := dialIdentityPeer(ctx, locator.Address)
		if err != nil {
			return err
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		binding := startupIdentityBinding(r)
		if len(args) > 1 && args[1] == "wrong-binding" {
			binding[0] ^= 1
		}
		closed := func(err error) bool {
			return errors.Is(err, io.EOF) || errors.Is(err, windows.WSAECONNRESET) || errors.Is(err, windows.WSAECONNABORTED) || errors.Is(err, windows.ERROR_BROKEN_PIPE) || errors.Is(err, windows.ERROR_NO_DATA)
		}
		if _, err = conn.Write(binding[:]); err != nil {
			if closed(err) {
				return nil
			}
			return err
		}
		var reply startupIdentityReply
		err = json.NewDecoder(conn).Decode(&reply)
		if closed(err) {
			return nil
		}
		if err == nil && reply.Config == nil && reply.Status == "verify-independently" {
			return nil
		}
		return fmt.Errorf("untrusted client was not explicitly rejected: reply=%+v err=%v", reply, err)
	}
	if len(args) > 1 && args[1] == "cancel-running" {
		// The driver signals only after it has opened the live helper's OS
		// process handle. Cancel the caller's context, not the process.
		bounded, stop := context.WithCancel(ctx)
		defer stop()
		go func() {
			var token [1]byte
			if _, err := io.ReadFull(os.Stdin, token[:]); err == nil {
				stop()
			}
		}()
		_, err := readServiceStartupIdentity(bounded, winPeerPaths(root), r)
		if err == nil || bounded.Err() != context.Canceled {
			return fmt.Errorf("active cancellation: result=%v context=%v", err, bounded.Err())
		}
		return nil
	}
	if len(args) > 1 && args[1] == "cancel-queued" {
		bounded, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		_, err := readServiceStartupIdentity(bounded, winPeerPaths(root), r)
		if err == nil || bounded.Err() != context.DeadlineExceeded {
			return fmt.Errorf("queued client result=%v context=%v", err, bounded.Err())
		}
		return nil
	}
	cfg, err := readServiceStartupIdentity(ctx, winPeerPaths(root), r)
	if err != nil || cfg.ReleaseID != r.TargetReleaseID {
		return fmt.Errorf("service target=%q expected=%q error=%v", cfg.ReleaseID, r.TargetReleaseID, err)
	}
	return nil
}

func checkWinKernelPeer(conn net.Conn, want update.ProcessIdentity, image string) error {
	// Some Windows AF_UNIX providers return the DWORD but report zero bytes.
	// Observe the ioctl independently of the program's parser when applicable.
	if sock, ok := conn.(*net.UnixConn); ok {
		raw, err := sock.SyscallConn()
		if err != nil {
			return err
		}
		var pid, size uint32
		var ioctlErr error
		err = raw.Control(func(fd uintptr) {
			ioctlErr = windows.WSAIoctl(windows.Handle(fd), windows.IOC_OUT|windows.IOC_VENDOR|256, nil, 0, (*byte)(unsafe.Pointer(&pid)), 4, &size, nil, 0)
		})
		if err != nil || ioctlErr != nil || int(pid) != want.PID || (size != 0 && size != 4) {
			return fmt.Errorf("raw AF_UNIX pid=%d size=%d want=%d: %v", pid, size, want.PID, errors.Join(err, ioctlErr))
		}
		fmt.Fprintf(os.Stderr, "AF_UNIX kernel pid=%d returned bytes=%d\n", pid, size)
	}
	got, err := identityPeerProcess(conn)
	if err != nil || got != want {
		return fmt.Errorf("kernel peer=%+v want=%+v: %v", got, want, err)
	}
	info, err := os.Stat(image)
	if err != nil {
		return err
	}
	if !processIsManager(got, info) {
		return fmt.Errorf("peer %v does not own image %q", got, image)
	}
	got.StartID++
	if processIsManager(got, info) {
		return errors.New("stale process creation time accepted")
	}
	return nil
}

type winPeerChild struct {
	input  io.WriteCloser
	pid    int
	done   chan struct{}
	err    error
	output bytes.Buffer
}

func startWinPeerChild(t *testing.T, ctx context.Context, image, root, locator string, args ...string) *winPeerChild {
	t.Helper()
	child := &winPeerChild{done: make(chan struct{})}
	cmd := exec.CommandContext(ctx, image, args...)
	cmd.Env = append(os.Environ(), winPeerFixture+"="+root, startupIdentityEnv+"="+locator)
	var err error
	child.input, err = cmd.StdinPipe()
	requireOwnerFixture(t, err)
	cmd.Stdout = &child.output
	cmd.Stderr = &child.output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	child.pid = cmd.Process.Pid
	go func() { child.err = cmd.Wait(); close(child.done) }()
	t.Cleanup(func() {
		select {
		case <-child.done:
			return
		default:
			_ = cmd.Process.Kill()
			<-child.done
		}
	})
	return child
}
func (c *winPeerChild) signal(t *testing.T) {
	t.Helper()
	_, err := c.input.Write([]byte{1})
	requireOwnerFixture(t, err)
}
func (c *winPeerChild) wait(t *testing.T) {
	t.Helper()
	<-c.done
	if err := c.err; err != nil {
		t.Fatalf("process %d: %v\n%s", c.pid, err, c.output.String())
	}
}

func TestWindowsStartupIdentityKernelPeers(t *testing.T) {
	root := t.TempDir()
	long := filepath.Join(root, strings.Repeat("长目录", 15))
	requireOwnerFixture(t, os.MkdirAll(long, 0700))
	t.Setenv("TEMP", long)
	t.Setenv("TMP", long)
	t.Setenv("SystemTemp", long)
	if len([]byte(os.TempDir())) <= 108 {
		t.Fatalf("test temp path not long enough: %s", os.TempDir())
	}
	serverImage, err := os.Executable()
	requireOwnerFixture(t, err)
	bytes, err := os.ReadFile(serverImage)
	requireOwnerFixture(t, err)
	clientImage := filepath.Join(root, "separate-peer.exe")
	replacementFile(t, clientImage, bytes)
	ln, addr, err := listenIdentityPeer()
	requireOwnerFixture(t, err)
	defer ln.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	child := startWinPeerChild(t, ctx, clientImage, root, "", "win-peer-roundtrip", addr, serverImage)
	expected, err := update.IdentifyProcess(child.pid)
	requireOwnerFixture(t, err)
	conn, err := ln.Accept()
	requireOwnerFixture(t, err)
	defer conn.Close()
	requireOwnerFixture(t, conn.SetDeadline(time.Now().Add(8*time.Second)))
	if err := checkWinKernelPeer(conn, expected, clientImage); err != nil {
		t.Fatal(err)
	}
	var ack [1]byte
	_, err = io.ReadFull(conn, ack[:])
	if err != nil {
		child.wait(t)
		t.Fatal(err)
	}
	_, err = conn.Write([]byte{1})
	requireOwnerFixture(t, err)
	child.wait(t)
	t.Logf("client process %d: %s", child.pid, strings.TrimSpace(child.output.String()))
}

type winPeerEvent struct {
	winPeerVerification
	release func()
	left    <-chan struct{}
}
type winVerifierLog struct {
	mu           sync.Mutex
	calls        []winPeerVerification
	peak, active int
	events       chan winPeerEvent
	supervised   chan winSupervisedServices
}

type winSupervisedServices struct {
	Services     []int
	StaleLocator int
}

func observeWinVerifiers(t *testing.T, hold bool) (*winVerifierLog, func()) {
	t.Helper()
	log := &winVerifierLog{events: make(chan winPeerEvent, 32), supervised: make(chan winSupervisedServices, 1)}
	finish := make(chan struct{})
	releaseAll := sync.OnceFunc(func() { close(finish) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/supervised" {
			var report winSupervisedServices
			if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&report); err != nil {
				http.Error(w, "invalid service report", 400)
				return
			}
			log.supervised <- report
			return
		}
		var v winPeerVerification
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&v); err != nil {
			http.Error(w, "invalid event", 400)
			return
		}
		release := make(chan struct{})
		log.mu.Lock()
		log.calls = append(log.calls, v)
		log.active++
		log.peak = max(log.peak, log.active)
		log.mu.Unlock()
		left := make(chan struct{})
		defer func() { log.mu.Lock(); log.active--; log.mu.Unlock(); close(left) }()
		log.events <- winPeerEvent{v, sync.OnceFunc(func() { close(release) }), left}
		if hold {
			select {
			case <-release:
			case <-finish:
			case <-r.Context().Done():
			}
		}
	}))
	t.Cleanup(func() { releaseAll(); server.Close() })
	t.Setenv(winPeerObserver, server.URL)
	return log, releaseAll
}

func (log *winVerifierLog) next(t *testing.T) winPeerEvent {
	t.Helper()
	select {
	case entry := <-log.events:
		return entry
	case <-time.After(10 * time.Second):
		t.Fatal("no verifier entered")
	}
	return winPeerEvent{}
}

// This process stands in only for process-compose: it is an actual child of
// the server and the actual parent of every supervised service. Keeping it
// alive also permits a sibling with the correct manager image to be tested.
func TestWindowsPeerSupervisorChild(t *testing.T) {
	root := os.Getenv(winPeerFixture)
	if root == "" {
		t.Skip("started by the installed manager fixture")
	}
	manager := filepath.Join(winPeerPaths(root).ResourcesRoot, "bin", "local-runtime-manager.exe")
	locator := os.Getenv(startupIdentityEnv)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	readSignal := func() { var b [1]byte; _, err := io.ReadFull(os.Stdin, b[:]); requireOwnerFixture(t, err) }
	readSignal() // manager has bound the listener to this supervisor PID
	var children []*winPeerChild
	var report winSupervisedServices
	for i := 0; i < 9; i++ {
		service := startWinPeerChild(t, ctx, manager, root, locator, "win-peer-service")
		children = append(children, service)
		report.Services = append(report.Services, service.pid)
	}
	var stale startupIdentityLocator
	requireOwnerFixture(t, json.Unmarshal([]byte(locator), &stale))
	stale.Manager.StartID++
	independent := startWinPeerChild(t, ctx, manager, root, string(replacementJSON(t, stale)), "win-peer-service")
	report.StaleLocator = independent.pid
	raw := replacementJSON(t, report)
	request, err := http.NewRequestWithContext(ctx, "POST", os.Getenv(winPeerObserver)+"/supervised", bytes.NewReader(raw))
	requireOwnerFixture(t, err)
	resp, err := http.DefaultClient.Do(request)
	requireOwnerFixture(t, err)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("supervisor registration: %s", resp.Status)
	}
	for _, child := range children {
		child.wait(t)
	}
	independent.wait(t)
	other := filepath.Join(winPeerPaths(root).ResourcesRoot, "bin", "lazymind-update-helper.exe")
	startWinPeerChild(t, ctx, other, root, locator, "win-peer-raw").wait(t)
	startWinPeerChild(t, ctx, manager, root, locator, "win-peer-raw", "wrong-binding").wait(t)
	readSignal() // sibling probe finished; supervisor may now exit
}

func TestWindowsStartupIdentitySharedAcrossProcesses(t *testing.T) {
	root := os.Getenv(winPeerFixture)
	if root == "" {
		root = makeWinPeerFixture(t)
		manager := filepath.Join(winPeerPaths(root).ResourcesRoot, "bin", "local-runtime-manager.exe")
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		startWinPeerChild(t, ctx, manager, root, "", "-test.run=^TestWindowsStartupIdentitySharedAcrossProcesses$", "-test.v").wait(t)
		return
	}
	resolveRuntimeRecoveryRoot = func() (string, error) { return filepath.Join(root, "updater"), nil }
	r, err := update.ReadNativeRecord(filepath.Join(root, "updater"))
	requireOwnerFixture(t, err)
	if r == nil {
		t.Fatal("missing activated native record")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	log, release := observeWinVerifiers(t, true)
	defer release()
	cfg := RuntimeConfig{Profile: "desktop", OwnerToken: r.Owner, UpdateBootstrap: &RuntimeUpdateBootstrap{TransactionID: r.TransactionID, Owner: r.Owner, ReleaseID: r.TargetReleaseID}}
	s := newStartupIdentityServer(ctx, cfg, winPeerPaths(root))
	if s == nil {
		t.Fatal("the installed manager did not open its shared endpoint")
	}
	defer s.cancel()
	defer s.stopAccepting()
	manager, err := os.Executable()
	requireOwnerFixture(t, err)
	raw, err := os.ReadFile(manager)
	requireOwnerFixture(t, err)
	supervisorImage := filepath.Join(root, "fixture-process-compose.exe")
	replacementFile(t, supervisorImage, raw)
	supervisor := startWinPeerChild(t, ctx, supervisorImage, root, s.locator, "-test.run=^TestWindowsPeerSupervisorChild$")
	s.serve(supervisor.pid)
	supervisor.signal(t)
	var report winSupervisedServices
	select {
	case report = <-log.supervised:
	case <-supervisor.done:
		t.Fatalf("supervisor exited before spawning services: %v %s", supervisor.err, supervisor.output.String())
	case <-ctx.Done():
		t.Fatal("supervisor did not report its services")
	}
	if len(report.Services) != 9 {
		t.Fatal("missing normal service processes", report)
	}
	image, err := installedManagerImage(winPeerPaths(root))
	requireOwnerFixture(t, err)
	seen := map[int]bool{}
	for _, pid := range append(report.Services, report.StaleLocator) {
		parent, err := identityPeerParent(pid)
		requireOwnerFixture(t, err)
		actor, err := update.IdentifyProcess(pid)
		requireOwnerFixture(t, err)
		if seen[pid] || parent != supervisor.pid || !processIsManager(actor, image) {
			t.Fatalf("unexpected service pid=%d parent=%d supervisor=%d", pid, parent, supervisor.pid)
		}
		seen[pid] = true
	}
	// The two checks are held until both paths and all services are live.
	// A shared helper may additionally verify the record's exact digest.
	var shared, independent bool
	for i := 0; i < 2; i++ {
		e := log.next(t)
		if len(e.Args) == 0 || e.Args[0] != "verify-identity" {
			t.Fatalf("wrong verifier action: %+v", e)
		}
		bound := len(e.Args) == 2 && e.Args[1] == r.InstalledManifestSHA256
		switch {
		case e.Parent == os.Getpid() && !shared && (len(e.Args) == 1 || bound):
			shared = true
		case e.Parent == report.StaleLocator && !independent && bound:
			independent = true
		default:
			t.Fatalf("unshared or unbound helper: %+v", e)
		}
	}
	if !shared || !independent {
		t.Fatal("one verification path is missing")
	}
	release()
	// Same image and correct binding, but this child of the server is a
	// sibling of the supervisor, outside its authenticated process tree.
	startWinPeerChild(t, ctx, manager, root, s.locator, "win-peer-raw").wait(t)
	supervisor.signal(t)
	supervisor.wait(t)
	log.mu.Lock()
	defer log.mu.Unlock()
	if len(log.calls) != 2 || log.calls[0].PID == log.calls[1].PID {
		t.Fatalf("unexpected verifier processes: %+v", log.calls)
	}

}

func TestWindowsStartupIdentityFallbackIsBoundedAcrossProcesses(t *testing.T) {
	root := makeWinPeerFixture(t)
	manager := filepath.Join(winPeerPaths(root).ResourcesRoot, "bin", "local-runtime-manager.exe")
	r, err := update.ReadNativeRecord(filepath.Join(root, "updater"))
	requireOwnerFixture(t, err)
	if r == nil {
		t.Fatal("missing activated native record")
	}
	log, release := observeWinVerifiers(t, true)
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	// Hold two real digest-bound helper processes. A third service's own
	// deadline must expire in the queue without creating its helper at all.
	a := startWinPeerChild(t, ctx, manager, root, "", "win-peer-service")
	first := log.next(t)
	b := startWinPeerChild(t, ctx, manager, root, "", "win-peer-service")
	second := log.next(t)
	if first.Parent != a.pid || second.Parent != b.pid {
		t.Fatal("the first two slots did not run in independent service processes")
	}
	firstTwo := []winPeerEvent{first, second}
	for _, e := range firstTwo {
		if len(e.Args) != 2 || e.Args[0] != "verify-identity" || e.Args[1] != r.InstalledManifestSHA256 {
			t.Fatalf("unbound verification: %+v", e)
		}
	}
	waiter := startWinPeerChild(t, ctx, manager, root, "", "win-peer-service", "cancel-queued")
	waiter.wait(t)
	log.mu.Lock()
	count, peak := len(log.calls), log.peak
	log.mu.Unlock()
	if count != 2 || peak != 2 {
		t.Fatalf("cancelled waiter launched a verifier: entries=%d concurrent=%d", count, peak)
	}
	// Keep the second slot occupied as the other seven services finish.
	// Each of the nine service processes must run its own bound verifier.
	first.release()
	a.wait(t)
	// While b still occupies one slot, cancel a service whose helper is
	// demonstrably running in the other. A signaled process handle proves
	// actual helper exit rather than merely a closed observation connection.
	active := startWinPeerChild(t, ctx, manager, root, "", "win-peer-service", "cancel-running")
	running := log.next(t)
	if running.Parent != active.pid || len(running.Args) != 2 || running.Args[0] != "verify-identity" || running.Args[1] != r.InstalledManifestSHA256 {
		t.Fatalf("unexpected active verifier: %+v", running)
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(running.PID))
	requireOwnerFixture(t, err)
	defer windows.CloseHandle(handle)
	status, err := windows.WaitForSingleObject(handle, 0)
	requireOwnerFixture(t, err)
	if status != uint32(windows.WAIT_TIMEOUT) {
		t.Fatal("helper had exited before cancellation")
	}
	active.signal(t)
	status, err = windows.WaitForSingleObject(handle, 5000)
	requireOwnerFixture(t, err)
	if status != windows.WAIT_OBJECT_0 {
		t.Fatal("cancelled service left its verifier alive")
	}
	active.wait(t)
	select {
	case <-running.left:
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled helper connection did not close")
	}
	children := map[int]*winPeerChild{}
	for i := 0; i < 7; i++ {
		child := startWinPeerChild(t, ctx, manager, root, "", "win-peer-service")
		children[child.pid] = child
	}
	for len(children) > 0 {
		event := log.next(t)
		child := children[event.Parent]
		if child == nil || len(event.Args) != 2 || event.Args[0] != "verify-identity" || event.Args[1] != r.InstalledManifestSHA256 {
			t.Fatalf("unexpected additional verifier: %+v", event)
		}
		event.release()
		child.wait(t)
		delete(children, event.Parent)
	}
	second.release()
	b.wait(t)
	log.mu.Lock()
	defer log.mu.Unlock()
	if len(log.calls) != 10 || log.peak != 2 {
		t.Fatalf("unexpected fallback entries/peak: %+v / %d", log.calls, log.peak)
	}
}
