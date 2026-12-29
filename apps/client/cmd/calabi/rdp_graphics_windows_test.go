package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

func TestRDPGraphicsPolicies(t *testing.T) {
	// All paths, including simulated HKLM policy paths, are relative to this
	// unique disposable HKCU key.
	path := fmt.Sprintf(`Software\CalabiRDPTest-%d`, time.Now().UnixNano())
	root, existed, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS|rdpView)
	if err != nil || existed {
		t.Fatalf("create isolated key: %v, existed=%t", err, existed)
	}
	defer func() {
		for _, sub := range []string{rdpServerKey, rdpPolicyKey, rdpBackupKey} {
			for sub != "" {
				_ = registry.DeleteKey(root, sub)
				i := strings.LastIndexByte(sub, '\\')
				if i < 0 {
					break
				}
				sub = sub[:i]
			}
		}
		root.Close()
		if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil {
			t.Error(err)
		}
	}()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(previous, want bool) {
		t.Helper()
		got, err := checkRDPGraphics(root, previous)
		must(err)
		if got != want {
			t.Fatalf("applied=%t, want %t", got, want)
		}
	}
	check(false, false)
	server, _, err := registry.CreateKey(root, rdpServerKey, registry.ALL_ACCESS|rdpView)
	must(err)
	defer server.Close()
	must(server.SetDWordValue(rdpDeny, 1))
	check(false, false)
	if _, err := registry.OpenKey(root, rdpPolicyKey, registry.READ|rdpView); !errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("disabled RDP created policy key: %v", err)
	}

	// Existing enabled installation on upgrade.
	must(server.SetDWordValue(rdpDeny, 0))
	check(false, true)
	policy, err := registry.OpenKey(root, rdpPolicyKey, registry.ALL_ACCESS|rdpView)
	must(err)
	defer policy.Close()
	backup, err := registry.OpenKey(root, rdpBackupKey, registry.ALL_ACCESS|rdpView)
	must(err)
	defer backup.Close()
	for _, name := range rdpGraphicsValues {
		v, typ, err := policy.GetIntegerValue(name)
		must(err)
		if v != 1 || typ != registry.DWORD {
			t.Fatalf("%s=%d type=%d", name, v, typ)
		}
		s, _, err := backup.GetStringValue(name)
		must(err)
		if s != "absent:enabled" {
			t.Fatalf("%s backup=%q", name, s)
		}
	}
	must(policy.DeleteValue(rdpGraphicsValues[0]))
	check(true, true)
	check(false, true)
	if _, _, err := policy.GetValue(rdpGraphicsValues[0], nil); !errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("administrator removal was not preserved: %v", err)
	}

	// Simulate a fresh mixed configuration with an explicit machine deny.
	for _, name := range rdpGraphicsValues {
		must(backup.DeleteValue(name))
	}
	must(policy.SetDWordValue(rdpDeny, 1))
	must(policy.SetDWordValue(rdpGraphicsValues[1], 0))
	must(policy.SetStringValue(rdpGraphicsValues[2], "custom"))
	check(true, false)
	if _, _, err := policy.GetValue(rdpGraphicsValues[0], nil); !errors.Is(err, registry.ErrNotExist) {
		t.Fatalf("machine deny ignored: %v", err)
	}
	must(policy.DeleteValue(rdpDeny))
	check(false, true)
	v, _, err := policy.GetIntegerValue(rdpGraphicsValues[0])
	must(err)
	if v != 1 {
		t.Fatal("missing preference not enabled")
	}
	v, _, err = policy.GetIntegerValue(rdpGraphicsValues[1])
	must(err)
	if v != 0 {
		t.Fatal("explicit disable overwritten")
	}
	s, _, err := policy.GetStringValue(rdpGraphicsValues[2])
	must(err)
	if s != "custom" {
		t.Fatal("unexpected type overwritten")
	}
}
