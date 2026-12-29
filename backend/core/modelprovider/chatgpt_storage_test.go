package modelprovider

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"lazymind/core/credentialvault"
)

func TestChatGPTLocalCredentialStorage(t *testing.T) {
	t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
	t.Setenv("LAZYMIND_CHATGPT_PLAN_PORT", "")
	t.Setenv("LAZYMIND_MODEL_PROVIDER_SECRET_KEY", "device-secret")
	s := newChatGPTService(chatGPTIssuer, chatGPTResource, t.TempDir())
	const user = "alice"
	id := chatGPTProviderID(user)
	path := filepath.Join(s.root, id+".json")
	profiles := chatGPTProfiles{Active: "a", Accounts: map[string]chatGPTAccount{
		"a": {ClientID: "a", Tokens: chatGPTTokens{Access: "access-original", Refresh: "refresh-original"}, HiddenModels: map[string]bool{"model": true}},
		"b": {ClientID: "b", Tokens: chatGPTTokens{Refresh: "refresh-second"}},
	}}
	data, err := json.Marshal(profiles)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := encryptModelProviderAPIKeyBytes(credentialKeyManager(), user, id, 1, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	read := func() []byte {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	check := func() {
		t.Helper()
		got, err := s.load(user)
		if err != nil || !reflect.DeepEqual(got, profiles) {
			t.Fatalf("profile round trip failed: %v", err)
		}
	}
	t.Run("missing old key does not create a replacement", func(t *testing.T) {
		store := &modelProviderTestKeyStore{values: make(map[string][]byte)}
		manager, err := credentialvault.NewLocalKeyManager(store, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		defer SetCredentialKeyManager(manager)()
		if _, err := s.load(user); err == nil || len(store.values) != 0 || string(read()) != legacy {
			t.Fatal("missing key must leave vault and file intact")
		}
	})
	t.Run("compose retains vault format", func(t *testing.T) {
		t.Setenv("LAZYMIND_CHATGPT_PLAN_PORT", "18082")
		t.Setenv("LAZYMIND_MODEL_PROVIDER_SECRET_KEY", "")
		check()
		if string(read()) != legacy {
			t.Fatal("Compose profile rewritten")
		}
	})
	check()
	migrated := read()
	if bytes.Equal(migrated, []byte(legacy)) || bytes.Contains(migrated, []byte("refresh-original")) {
		t.Fatal("expected encrypted migration")
	}
	defer SetCredentialKeyManager(nil)()
	check()
	if !bytes.Equal(read(), migrated) {
		t.Fatal("already migrated file rewritten")
	}
	if err := s.save(user, profiles); err != nil {
		t.Fatal(err)
	}
	check()
	current := read()
	if bytes.Contains(current, []byte("access-original")) || bytes.Contains(current, []byte("refresh-second")) {
		t.Fatal("plaintext credentials")
	}
	if err := os.WriteFile(filepath.Join(s.root, chatGPTProviderID("bob")+".json"), current, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.load("bob"); err == nil {
		t.Fatal("accepted another user's file")
	}
	t.Run("invalid nonce", func(t *testing.T) {
		if err := os.WriteFile(path, []byte(`{"enc":"aes-gcm","nonce":"AA==","v":"AA=="}`), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.load(user); err == nil {
			t.Fatal("accepted invalid nonce")
		}
		if err := os.WriteFile(path, current, 0600); err != nil {
			t.Fatal(err)
		}
	})
	for _, key := range []string{"other-device", ""} {
		t.Setenv("LAZYMIND_MODEL_PROVIDER_SECRET_KEY", key)
		if _, err := s.load(user); err == nil || !bytes.Equal(read(), current) {
			t.Fatal("incorrect key must not replace credentials")
		}
	}
	if err := s.save(user, profiles); err == nil || !bytes.Equal(read(), current) {
		t.Fatal("must not encrypt with a default key")
	}
}
