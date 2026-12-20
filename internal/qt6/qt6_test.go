//go:build linux

package qt6

import "testing"

func TestQt6VersionAndCallbackRegistry(t *testing.T) {
	qtVer := Version()
	if qtVer == "" || qtVer[0] != '6' {
		t.Fatalf("expected Qt 6.x version, got %q", qtVer)
	}

	called := false
	id := registerSignalCB(func() { called = true })
	goQtSignalDispatch(cUintptr(id))
	if !called {
		t.Fatal("expected registered signal callback to dispatch")
	}
	goQtSignalRelease(cUintptr(id))
}
