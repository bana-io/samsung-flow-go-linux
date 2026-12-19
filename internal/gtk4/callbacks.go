//go:build linux

package gtk4

// #include <stdint.h>
import "C"

import (
	"strings"
	"sync"
	"sync/atomic"
)

var (
	nextCBID atomic.Uintptr

	cbMu        sync.RWMutex
	signalCBs   = make(map[uintptr]func())
	idleCBs     = make(map[uintptr]func())
	filePickCBs = make(map[uintptr]func([]string))
	dropCBs     = make(map[uintptr]func([]string))
	clipTextCBs = make(map[uintptr]func(string))
)

func registerSignalCB(fn func()) uintptr {
	id := nextCBID.Add(1)
	cbMu.Lock()
	signalCBs[id] = fn
	cbMu.Unlock()
	return id
}

func registerIdleCB(fn func()) uintptr {
	id := nextCBID.Add(1)
	cbMu.Lock()
	idleCBs[id] = fn
	cbMu.Unlock()
	return id
}

func registerFilePickCB(fn func([]string)) uintptr {
	id := nextCBID.Add(1)
	cbMu.Lock()
	filePickCBs[id] = fn
	cbMu.Unlock()
	return id
}

func registerDropCB(fn func([]string)) uintptr {
	id := nextCBID.Add(1)
	cbMu.Lock()
	dropCBs[id] = fn
	cbMu.Unlock()
	return id
}

func registerClipTextCB(fn func(string)) uintptr {
	id := nextCBID.Add(1)
	cbMu.Lock()
	clipTextCBs[id] = fn
	cbMu.Unlock()
	return id
}

//export goGTKSignalDispatch
func goGTKSignalDispatch(id C.uintptr_t) {
	cbMu.RLock()
	fn := signalCBs[uintptr(id)]
	cbMu.RUnlock()
	if fn != nil {
		fn()
	}
}

//export goGTKSignalRelease
func goGTKSignalRelease(id C.uintptr_t) {
	cbMu.Lock()
	delete(signalCBs, uintptr(id))
	delete(dropCBs, uintptr(id))
	cbMu.Unlock()
}

//export goGTKIdleDispatch
func goGTKIdleDispatch(id C.uintptr_t) {
	cbMu.Lock()
	fn := idleCBs[uintptr(id)]
	delete(idleCBs, uintptr(id))
	cbMu.Unlock()
	if fn != nil {
		fn()
	}
}

//export goGTKFilesPicked
func goGTKFilesPicked(id C.uintptr_t, cJoined *C.char) {
	cbMu.Lock()
	fn := filePickCBs[uintptr(id)]
	delete(filePickCBs, uintptr(id))
	cbMu.Unlock()
	if fn == nil || cJoined == nil {
		return
	}
	raw := C.GoString(cJoined)
	var paths []string
	for _, line := range strings.Split(raw, "\n") {
		if line != "" {
			paths = append(paths, line)
		}
	}
	if len(paths) > 0 {
		fn(paths)
	}
}

//export goGTKDropFiles
func goGTKDropFiles(id C.uintptr_t, cJoined *C.char) {
	cbMu.RLock()
	fn := dropCBs[uintptr(id)]
	cbMu.RUnlock()
	if fn == nil || cJoined == nil {
		return
	}
	raw := C.GoString(cJoined)
	var paths []string
	for _, line := range strings.Split(raw, "\n") {
		if line != "" {
			paths = append(paths, line)
		}
	}
	if len(paths) > 0 {
		fn(paths)
	}
}

//export goGTKClipTextRead
func goGTKClipTextRead(id C.uintptr_t, cText *C.char) {
	cbMu.Lock()
	fn := clipTextCBs[uintptr(id)]
	delete(clipTextCBs, uintptr(id))
	cbMu.Unlock()
	if fn != nil && cText != nil {
		fn(C.GoString(cText))
	}
}
