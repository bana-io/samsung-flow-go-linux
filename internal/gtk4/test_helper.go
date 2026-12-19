//go:build linux

package gtk4

// #include <stdint.h>
import "C"

// C_uintptr converts a Go uintptr to C.uintptr_t for internal tests.
func C_uintptr(v uintptr) C.uintptr_t {
	return C.uintptr_t(v)
}
