//go:build linux

package gtk4

import "testing"

func TestGTKAndAdwaitaVersionsAndCallbackRegistry(t *testing.T) {
	gtkVer, adwVer := Versions()
	if gtkVer == "" || gtkVer[0] != '4' {
		t.Fatalf("expected GTK 4.x version, got %q", gtkVer)
	}
	if adwVer == "" || adwVer[0] != '1' {
		t.Fatalf("expected Libadwaita 1.x version, got %q", adwVer)
	}

	called := false
	id := registerSignalCB(func() { called = true })
	goGTKSignalDispatch(C_uintptr(id))
	if !called {
		t.Fatal("expected registered signal callback to dispatch")
	}
	goGTKSignalRelease(C_uintptr(id))
}
