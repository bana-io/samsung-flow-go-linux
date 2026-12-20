//go:build linux

package qt6

// #include <stdint.h>
import "C"

func cUintptr(v uintptr) C.uintptr_t {
	return C.uintptr_t(v)
}
