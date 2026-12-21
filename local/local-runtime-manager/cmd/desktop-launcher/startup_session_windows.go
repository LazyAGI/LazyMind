package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"time"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/identitypeer"
	"golang.org/x/sys/windows"
)

// One launcher, one target startup. A normal launch, a repair and a restart
// after activation all retain the original independent verification path.
func runWindowsDesktop(cmd *exec.Cmd, launcher string) error {
	cmd.Env = slices.DeleteFunc(cmd.Env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(name, identitypeer.LaunchEnv)
	})
	raw, err := base64.StdEncoding.DecodeString(embeddedConfig)
	var cfg update.Config
	if err != nil || installerWarmup() || json.Unmarshal(raw, &cfg) != nil || cfg.Mode != "windows-policy" ||
		cfg.UpdaterProtocol != 2 || update.ValidateConfig(cfg) != nil {
		return cmd.Run()
	}
	root, err := resolveLauncherUpdaterRoot()
	if err != nil {
		return cmd.Run()
	}
	r, err := update.ReadWindowsLaunchRecord(context.Background(), root)
	if err != nil || r == nil || r.Mode != cfg.Mode || !r.WindowsInstallVerified || r.Phase != "installing" ||
		r.TargetActor != nil || r.Owner != "" || r.RepairTarget != nil || len(r.Activation) != 0 ||
		r.TargetReleaseID != cfg.ReleaseID || r.TargetVersion != cfg.Version ||
		!update.SameWindowsStartupFile(filepath.Join(r.InstallationRoot, "bin", "lazymind-update-helper.exe"),
			filepath.Join(filepath.Dir(launcher), "resources", "runtime", "bin", "lazymind-update-helper.exe")) {
		return cmd.Run()
	}
	self, err := update.CurrentProcessIdentity()
	if err != nil {
		return cmd.Run()
	}
	listener, token, err := identitypeer.Listen()
	if err != nil {
		return cmd.Run()
	}
	cmd.Env = append(cmd.Env, identitypeer.LaunchEnv+"="+token)
	if err := cmd.Start(); err != nil {
		listener.Close()
		return err
	}
	electron, err := update.IdentifyProcess(cmd.Process.Pid)
	if err != nil {
		listener.Close()
		return cmd.Wait()
	}
	// Activation and Up may each take 30 minutes. The helper has its own,
	// much shorter timeout. Never extend the lifetime on a retry.
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Minute)
	session := startupSession{root: root, cfg: cfg, record: r, launcher: self, electron: electron}
	done := make(chan struct{})
	go func() {
		defer close(done)
		session.serve(ctx, listener)
	}()
	err = cmd.Wait()
	cancel()
	listener.Close()
	<-done
	return err
}

type startupSession struct {
	root               string
	cfg                update.Config
	record             *update.NativeRecord
	launcher, electron update.ProcessIdentity
	owner              [sha256.Size]byte
	unpin              func()
	rejected           bool
}

func (s *startupSession) retire() {
	s.rejected = true
	if s.unpin != nil {
		s.unpin()
		s.unpin = nil
	}
}

// Serialize the handful of startup requests. A successful reply is issued
// only while both the requester and this session hold independent read pins.
func (s *startupSession) serve(ctx context.Context, listener *identitypeer.Listener) {
	defer listener.Close()
	defer s.retire()
	for ctx.Err() == nil {
		if listener.SetDeadline(time.Now().Add(time.Second)) != nil {
			return
		}
		conn, err := listener.Accept()
		if err != nil {
			var timeout net.Error
			if !errors.As(err, &timeout) || !timeout.Timeout() {
				return
			}
			// A completed or aborted transaction need not wait for Electron
			// to exit. Keep a rejection available for conflicting live records.
			r, err := update.ReadWindowsLaunchRecord(ctx, s.root)
			if err != nil && update.ErrorCode(err) == "update_transaction_busy" {
				continue
			}
			if err == nil && (r == nil || r.Phase == "repair") {
				return
			}
			if err != nil || !s.matches(r) {
				s.retire()
			} else {
				s.record = r
			}
			continue
		}
		verdict := s.respond(ctx, conn)
		conn.Close()
		if verdict == identitypeer.Independent {
			return
		}
		if verdict == identitypeer.Rejected {
			s.retire()
		}
	}
}

func (s *startupSession) respond(ctx context.Context, conn net.Conn) byte {
	client, err := identitypeer.Process(conn, identitypeer.PID)
	if err != nil {
		return 0
	}
	if !identitypeer.LaunchChain(client, s.electron, s.launcher, s.record.InstallationRoot) {
		_, _ = conn.Write([]byte{identitypeer.Rejected})
		return 0
	}
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var req identitypeer.LaunchRequest
	if binary.Read(conn, binary.LittleEndian, &req) != nil {
		return 0
	}
	status := identitypeer.Rejected
	if !s.rejected {
		status = s.verify(ctx, req)
	}
	conn.SetWriteDeadline(time.Now().Add(time.Second))
	_, _ = conn.Write([]byte{status})
	return status
}

// The only permitted transition is the activation written for the Electron
// child we started. Retain the entire resulting record for subsequent checks.
func (s *startupSession) matches(r *update.NativeRecord) bool {
	if r == nil {
		return false
	}
	expected := *s.record
	if expected.Phase == "installing" && r.Phase == "activated" && s.unpin != nil {
		var activation struct {
			TransactionID, Owner, ReleaseID, DataProfile, ComponentMode string
			Actor                                                       update.ProcessIdentity
		}
		if r.TargetActor == nil || *r.TargetActor != s.electron || r.Owner == "" || sha256.Sum256([]byte(r.Owner)) != s.owner ||
			json.Unmarshal(r.Activation, &activation) != nil || activation.Actor != s.electron || activation.Owner != r.Owner ||
			activation.TransactionID != r.TransactionID || activation.ReleaseID != r.TargetReleaseID ||
			activation.DataProfile != r.TargetDataProfile || activation.ComponentMode != r.ComponentMode {
			return false
		}
		expected.Phase, expected.TargetActor, expected.Owner, expected.Activation = r.Phase, r.TargetActor, r.Owner, r.Activation
	}
	return reflect.DeepEqual(&expected, r)
}

func (s *startupSession) verify(ctx context.Context, req identitypeer.LaunchRequest) byte {
	r, err := update.ReadNativeRecord(s.root)
	if err != nil || !s.matches(r) || req.Binding != identitypeer.LaunchBinding(r, s.cfg) {
		return identitypeer.Rejected
	}
	if s.unpin == nil {
		release, err := update.PinWindowsManifest(ctx, r.InstallationRoot, r.InstalledManifestSHA256)
		if err != nil {
			return identitypeer.Independent
		}
		s.unpin, s.owner = release, req.Owner
		if !s.verifyInstallation(ctx) {
			return identitypeer.Rejected
		}
	}
	current, err := update.ReadNativeRecord(s.root)
	if err != nil || ctx.Err() != nil || !reflect.DeepEqual(current, r) || req.Owner != s.owner {
		return identitypeer.Rejected
	}
	s.record = r
	return identitypeer.Verified
}

func (s *startupSession) verifyInstallation(ctx context.Context) bool {
	bounded, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	r := s.record
	cmd := exec.CommandContext(bounded, filepath.Join(r.InstallationRoot, "bin", "lazymind-update-helper.exe"), "verify-identity", r.InstalledManifestSHA256)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
	var output bytes.Buffer
	cmd.Stdout = &output
	var reply struct {
		Status string
		Config update.Config
	}
	return update.StartInstalledIdentityHelper(bounded, s.root, r.InstallationRoot, cmd.Start) == nil &&
		cmd.Wait() == nil && output.Len() <= 1<<20 && json.Unmarshal(output.Bytes(), &reply) == nil &&
		reply.Status == "enabled" && reflect.DeepEqual(reply.Config, s.cfg)
}
