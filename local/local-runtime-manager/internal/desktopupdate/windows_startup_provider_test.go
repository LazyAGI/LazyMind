package desktopupdate

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

// This narrow check authenticates the party reporting an already verified,
// still protected tree. It must never be sufficient to admit a startup alone.
func TestWindowsStartupProviderTrust(t *testing.T) {
	f := newInstalledManifestFixture(t)
	signed := f.envelope(t, f.policy.private)
	cfg := f.policy.config
	cfg.ReleaseID, cfg.Version = "windows-amd64-1.1.0", "1.1.0"
	check := func(raw []byte, digest string) error {
		return VerifyWindowsStartupProvider(t.Context(), f.root, raw, cfg, digest)
	}
	digest := digestBytes(signed)
	if err := check(signed, digest); err != nil {
		t.Fatal(err)
	}
	if check(signed, digestBytes([]byte("another transaction manifest"))) == nil {
		t.Fatal("accepted a different transaction digest")
	}
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	foreign := f.envelope(t, other)
	if check(foreign, digestBytes(foreign)) == nil {
		t.Fatal("trusted a matching digest without authenticating the release key")
	}
	f.writeFile(t, "LazyMind.exe", []byte("Installed fixture: LazyMind.exe"))
	if check(signed, digest) == nil {
		t.Fatal("trusted a replaced same-size launcher by its path")
	}
	f.writeFile(t, "LazyMind.exe", []byte("installed fixture: LazyMind.exe"))
	f.writeFile(t, "resources/app.asar", []byte("Installed fixture: resources/app.asar"))
	if VerifyWindowsInstalledManifest(t.Context(), f.root, signed, cfg, nil) == nil {
		t.Fatal("full installation check missed modified app.asar")
	}
	if err := check(signed, digest); err != nil {
		t.Fatalf("authenticating the launcher repeated the application scan: %v", err)
	}
}
