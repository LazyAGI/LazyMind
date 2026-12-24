package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

// The locator is inherited by the live process-compose supervisor. It confers
// no authority: both ends identify their peer via the OS before exchanging data.
const startupIdentityEnv = "LAZYMIND_STARTUP_IDENTITY_PEER"
const nativeIdentityTimeout = 75 * time.Second

type startupIdentityLocator struct {
	Address string
	Manager desktopupdate.ProcessIdentity
}

func startupIdentityBinding(record *desktopupdate.NativeRecord) [sha256.Size]byte {
	release, version, _, _ := record.EffectiveTarget()
	raw, _ := json.Marshal([]string{record.TransactionID, record.Owner, release, version,
		record.InstallationRoot, record.RuntimeRoot, record.TrustDomain, record.Audience,
		record.Channel, record.SigningIdentity, record.Platform, record.Arch, record.PolicyDigest, startupManifestDigest(record)})
	return sha256.Sum256(raw)
}

func startupManifestDigest(record *desktopupdate.NativeRecord) string {
	if record.RepairTarget != nil {
		return record.RepairTarget.InstalledManifestSHA256
	}
	return record.InstalledManifestSHA256
}

func processIsManager(actor desktopupdate.ProcessIdentity, image os.FileInfo) bool {
	path, err := identityPeerExecutable(actor)
	if err != nil {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || !os.SameFile(info, image) {
		return false
	}
	alive, err := desktopupdate.SameProcess(actor)
	return err == nil && alive
}

func installedManagerImage(paths RuntimePaths) (os.FileInfo, error) {
	file, err := os.Open(filepath.Join(paths.ResourcesRoot, "bin", executableName("local-runtime-manager")))
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.Stat()
}

type startupIdentityServer struct {
	ctx            context.Context
	cancel         context.CancelFunc
	listener       net.Listener
	closeListener  sync.Once
	image          os.FileInfo
	paths          RuntimePaths
	locator        string
	binding        [sha256.Size]byte
	supervisor     desktopupdate.ProcessIdentity
	mu             sync.Mutex
	current        *startupVerification
	retired        bool
	manifestDigest string
	record         *desktopupdate.NativeRecord
	ready          chan struct{}
}

type startupIdentityReply struct {
	Status string                `json:"status"`
	Config *desktopupdate.Config `json:"config,omitempty"`
}

type startupVerification struct {
	ctx       context.Context
	done      chan struct{}
	drained   chan struct{}
	cancel    context.CancelFunc
	waiters   int
	reply     startupIdentityReply
	unchanged func() bool
}

// Emit only fixed stage/outcome labels and the numeric OS error. Socket paths,
// transaction owners and the untrusted request never go into service logs.
func windowsIdentityDiagnostic(stage, outcome string, err error) {
	if runtime.GOOS != "windows" {
		return
	}
	var code syscall.Errno
	if errors.As(err, &code) {
		fmt.Fprintf(os.Stderr, "Windows startup identity: phase=%s outcome=%s win32=%d\n", stage, outcome, uint32(code))
		return
	}
	fmt.Fprintf(os.Stderr, "Windows startup identity: phase=%s outcome=%s\n", stage, outcome)
}

func newStartupIdentityServer(ctx context.Context, cfg RuntimeConfig, paths RuntimePaths) *startupIdentityServer {
	bootstrap := cfg.UpdateBootstrap
	if cfg.Profile != "desktop" || bootstrap == nil || cfg.MaintenanceMode != "" {
		return nil
	}
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return nil
	}
	record, err := desktopupdate.ReadNativeRecord(root)
	if err != nil || record == nil || record.Phase != "activated" || record.TransactionID != bootstrap.TransactionID ||
		record.Owner == "" || record.Owner != cfg.OwnerToken || bootstrap.Owner != cfg.OwnerToken ||
		!sameRuntimePath(record.InstallationRoot, paths.ResourcesRoot) || !sameRuntimePath(record.RuntimeRoot, paths.RuntimeRoot) {
		return nil
	}
	release, _, _, _ := record.EffectiveTarget()
	if release != bootstrap.ReleaseID {
		return nil
	}
	if runtime.GOOS == "windows" && (record.Mode != "windows-policy" || !record.WindowsInstallVerified || startupManifestDigest(record) == "") {
		return nil
	}
	actor, err := desktopupdate.CurrentProcessIdentity()
	if err != nil {
		return nil
	}
	image, err := installedManagerImage(paths)
	if err != nil || !processIsManager(actor, image) {
		return nil
	}
	listener, address, err := listenIdentityPeer()
	if err != nil {
		windowsIdentityDiagnostic("peer_listen", "unavailable", err)
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &startupIdentityServer{ctx: ctx, cancel: cancel, listener: listener, image: image, paths: paths, binding: startupIdentityBinding(record)}
	context.AfterFunc(ctx, s.closeEndpoint)
	if runtime.GOOS == "windows" {
		s.manifestDigest = startupManifestDigest(record)
		s.record = record
		s.ready = make(chan struct{})
	}
	hint, _ := json.Marshal(startupIdentityLocator{Address: address, Manager: actor})
	s.locator = string(hint)
	return s
}

// At readiness, future service starts verify independently. Requests already
// admitted to the batch retain their bounded verification until they finish.
func (s *startupIdentityServer) stopAccepting() {
	s.mu.Lock()
	if !s.retired && s.ready != nil {
		close(s.ready)
	}
	s.retired = true
	s.mu.Unlock()
	s.closeEndpoint()
}

func (s *startupIdentityServer) closeEndpoint() {
	s.closeListener.Do(func() { _ = s.listener.Close() })
}

// Start accepting after the manager itself has launched and identified its
// supervisor. No PID file or PID supplied by a client participates in this decision.
func (s *startupIdentityServer) serve(pid int) {
	supervisor, err := desktopupdate.IdentifyProcess(pid)
	if err != nil {
		s.cancel()
		return
	}
	s.supervisor = supervisor
	go func() {
		defer s.closeEndpoint()
		slots := make(chan struct{}, 64)
		for {
			conn, err := s.listener.Accept()
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
				go func() {
					defer func() { <-slots }()
					s.handle(conn)
				}()
			default:
				_ = conn.Close()
			}
		}
	}()
}

func (s *startupIdentityServer) handle(conn net.Conn) {
	defer conn.Close()
	stop := context.AfterFunc(s.ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(nativeIdentityTimeout))
	actor, err := identityPeerProcess(conn)
	if err != nil {
		windowsIdentityDiagnostic("server_peer_pid", "rejected", err)
		return
	}
	if !identityPeerDescends(s.ctx, actor, s.supervisor) {
		windowsIdentityDiagnostic("server_peer_ancestry", "rejected", nil)
		return
	}
	if !processIsManager(actor, s.image) {
		windowsIdentityDiagnostic("server_peer_image", "rejected", nil)
		return
	}
	var binding [sha256.Size]byte
	if _, err := io.ReadFull(conn, binding[:]); err != nil || binding != s.binding {
		windowsIdentityDiagnostic("server_peer_binding", "rejected", err)
		return
	}
	flight := s.join()
	if flight == nil {
		// This connection was accepted before the normal readiness cutoff,
		// but never joined an in-flight verification.
		if s.ctx.Err() == nil {
			_ = json.NewEncoder(conn).Encode(startupIdentityReply{Status: "verify-independently"})
		}
		return
	}
	defer s.leave(flight)
	disconnected := make(chan struct{})
	go func() {
		var extra [1]byte
		_, _ = conn.Read(extra[:])
		close(disconnected)
	}()
	select {
	case <-disconnected:
		return
	case <-s.ctx.Done():
		return
	case <-flight.done:
		if flight.ctx.Err() != nil || flight.reply.Status == "" {
			return
		}
		if flight.unchanged != nil && !flight.unchanged() {
			return
		}
		_ = json.NewEncoder(conn).Encode(flight.reply)
	}
}

func (s *startupIdentityServer) join() *startupVerification {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.retired || s.ctx.Err() != nil {
		return nil
	}
	if s.current == nil {
		ctx, cancel := context.WithTimeout(s.ctx, nativeIdentityTimeout)
		s.current = &startupVerification{ctx: ctx, done: make(chan struct{}), drained: make(chan struct{}), cancel: cancel}
		if s.manifestDigest != "" {
			// Keep the bounded result available to staggered services in this startup.
			flight := s.current
			flight.waiters++
			go func() {
				select {
				case <-ctx.Done():
				case <-s.ready:
				}
				s.leave(flight)
			}()
		}
		go s.verify(ctx, s.current)
	}
	s.current.waiters++
	return s.current
}

func (s *startupIdentityServer) leave(flight *startupVerification) {
	s.mu.Lock()
	defer s.mu.Unlock()
	flight.waiters--
	if flight.waiters == 0 {
		if s.current == flight {
			s.current = nil
		}
		close(flight.drained)
		flight.cancel()
	}
}

func (s *startupIdentityServer) verify(ctx context.Context, flight *startupVerification) {
	if s.manifestDigest != "" {
		started := time.Now()
		flight.reply = startupIdentityReply{Status: "verification-failed"}
		release, err := pinStartupManifest(ctx, s.paths, s.manifestDigest)
		if err == nil {
			var cfg desktopupdate.Config
			var verifyErr error
			if s.record != nil {
				cfg, verifyErr = readPinnedWindowsIdentity(ctx, s.paths, s.record, s.record.Owner)
			} else {
				cfg, verifyErr = readInstalledUpdateConfiguration(ctx, s.paths, "verify-identity", s.manifestDigest)
			}
			if verifyErr == nil && cfg.Mode == "windows-policy" && ctx.Err() == nil {
				flight.reply = startupIdentityReply{Status: "verified", Config: &cfg}
			} else {
				windowsIdentityDiagnostic("shared_verify", "failed", verifyErr)
			}
			_, _ = fmt.Fprintf(os.Stderr, "Windows startup identity: shared manifest verification completed (verified=%t, elapsed=%s)\n", flight.reply.Config != nil, time.Since(started).Round(time.Millisecond))
		} else if errors.Is(err, os.ErrPermission) || startupManifestBusy(err) {
			// No shared proof is issued when the OS cannot protect every input.
			flight.reply = startupIdentityReply{Status: "verify-independently"}
			windowsIdentityDiagnostic("shared_pin", "busy", err)
		} else {
			windowsIdentityDiagnostic("shared_pin", "failed", err)
		}
		close(flight.done)
		<-flight.drained
		if release != nil {
			release()
		}
		return
	}
	unchanged, release, watchErr := watchStartupIdentityInputs(s.paths)
	if release != nil {
		defer release()
	}
	defer func() {
		close(flight.done)
		// Keep the observation and Windows file handles live through each
		// waiter's last check and response. A disconnected caller also leaves.
		<-flight.drained
	}()
	var before [sha256.Size]byte
	var verified desktopupdate.Config
	var err error
	verifyIndependently := watchErr != nil
	if !verifyIndependently {
		flight.unchanged = unchanged
		if unchanged() {
			before, err = snapshotStartupIdentityInputs(ctx, s.paths)
			if err == nil {
				verified, err = readNativeConfiguration(ctx, s.paths)
			} else if errors.Is(err, errStartupObservationUnavailable) {
				verifyIndependently = true
			}
		} else {
			err = updateStateFailure("native_install_unavailable")
		}
	}
	// Once the provider returns, new callers need another verification even
	// while this batch's final package check or response delivery is pending.
	s.mu.Lock()
	if s.current == flight {
		s.current = nil
	}
	s.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if verifyIndependently {
		// The filesystem could not supply an initial observation. No shared
		// verifier has run, so each caller can still verify independently.
		flight.reply = startupIdentityReply{Status: "verify-independently"}
		return
	}
	if err != nil || !unchanged() {
		return
	}
	after, err := snapshotStartupIdentityInputs(ctx, s.paths)
	if err == nil && ctx.Err() == nil && before == after && unchanged() {
		flight.reply = startupIdentityReply{Status: "verified", Config: &verified}
	}
}

// Only sealed internal service startup calls this function. A missing or
// unauthenticated endpoint leaves the normal independent verification available.
func readServiceStartupIdentity(ctx context.Context, paths RuntimePaths, record *desktopupdate.NativeRecord) (desktopupdate.Config, error) {
	bounded, cancel := context.WithTimeout(ctx, nativeIdentityTimeout)
	defer cancel()
	verifyIndependently := func(reason string) (desktopupdate.Config, error) {
		if runtime.GOOS == "windows" && record.Mode == "windows-policy" {
			// Waiting for another process is bounded by the caller's startup
			// context. The verifier gets its own timeout only once it can run.
			return verifyWindowsStartupIndependently(ctx, paths, startupManifestDigest(record), reason)
		}
		return readNativeConfiguration(bounded, paths)
	}
	if (runtime.GOOS == "windows") != (record.Mode == "windows-policy") {
		return verifyIndependently("platform")
	}
	var hint startupIdentityLocator
	locator := os.Getenv(startupIdentityEnv)
	if len(locator) == 0 || len(locator) > 4096 || json.Unmarshal([]byte(locator), &hint) != nil || hint.Address == "" || hint.Manager.PID <= 0 || hint.Manager.StartID == 0 {
		return verifyIndependently("locator")
	}
	conn, err := dialIdentityPeer(bounded, hint.Address)
	if err != nil {
		windowsIdentityDiagnostic("peer_dial", "unavailable", err)
		return verifyIndependently("dial")
	}
	defer conn.Close()
	// Close on the caller's context itself. A separate socket deadline can
	// wake the read before that context has actually observed its deadline.
	stop := context.AfterFunc(bounded, func() { _ = conn.Close() })
	defer stop()
	server, peerErr := identityPeerProcess(conn)
	self, selfErr := desktopupdate.CurrentProcessIdentity()
	image, imageErr := installedManagerImage(paths)
	if peerErr != nil || server != hint.Manager || selfErr != nil || imageErr != nil ||
		!processIsManager(server, image) || !processIsManager(self, image) || !identityPeerDescends(bounded, self, server) {
		if runtime.GOOS == "windows" {
			windowsIdentityDiagnostic("client_peer", "rejected", errors.Join(peerErr, selfErr, imageErr))
			_ = conn.Close()
		}
		return verifyIndependently("peer")
	}
	reply, interrupted, err := exchangeStartupIdentity(conn, startupIdentityBinding(record))
	if runtime.GOOS == "windows" {
		if callerErr := ctx.Err(); callerErr != nil {
			return desktopupdate.Config{}, callerErr
		}
		if interrupted {
			_ = conn.Close()
			windowsIdentityDiagnostic("peer_exchange", "interrupted", err)
			return verifyIndependently("peer_interrupted")
		}
	}
	if err != nil || bounded.Err() != nil {
		windowsIdentityDiagnostic("peer_reply", "invalid", err)
		return desktopupdate.Config{}, updateStateFailure("native_install_unavailable")
	}
	if reply.Status == "verify-independently" && reply.Config == nil {
		if runtime.GOOS == "windows" {
			_ = conn.Close()
		}
		return verifyIndependently("pin_or_retired")
	}
	if reply.Status != "verified" || reply.Config == nil || desktopupdate.ValidateConfig(*reply.Config) != nil {
		return desktopupdate.Config{}, updateStateFailure("native_install_unavailable")
	}
	// Both peers must still belong to the installation that made this request.
	current, err := installedManagerImage(paths)
	if err != nil || !os.SameFile(image, current) || !processIsManager(server, current) || !processIsManager(self, current) {
		return desktopupdate.Config{}, updateStateFailure("native_install_unavailable")
	}
	return *reply.Config, nil
}

// Called only after OS peer authentication. Transport loss before a complete
// reply supplies no verdict. Invalid JSON, schema errors and an exhausted
// input limit are protocol failures, not reasons to retry verification.
func exchangeStartupIdentity(conn net.Conn, binding [sha256.Size]byte) (startupIdentityReply, bool, error) {
	var reply startupIdentityReply
	n, err := conn.Write(binding[:])
	if err != nil {
		return reply, true, err
	}
	if n != len(binding) {
		return reply, true, io.ErrShortWrite
	}
	limited := &io.LimitedReader{R: conn, N: 1 << 20}
	err = json.NewDecoder(limited).Decode(&reply)
	if err == nil || limited.N == 0 {
		return reply, false, err
	}
	var op *net.OpError
	var timed net.Error
	interrupted := errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) || errors.As(err, &op) || (errors.As(err, &timed) && timed.Timeout())
	return reply, interrupted, err
}
