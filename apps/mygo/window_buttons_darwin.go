//go:build darwin

package main

import (
	"log"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// showWindowButtons unhides the standard window buttons of a frameless
// window: mygo hides them when it creates one, and only a frameless window
// takes a corner radius.
func showWindowButtons(window uintptr) {
	objcLib, err := purego.Dlopen("/usr/lib/libobjc.A.dylib", purego.RTLD_GLOBAL|purego.RTLD_NOW)
	if err != nil {
		log.Printf("window buttons: %v", err)
		return
	}
	msgSend, err := purego.Dlsym(objcLib, "objc_msgSend")
	if err != nil {
		log.Printf("window buttons: %v", err)
		return
	}
	send := func(obj uintptr, selector string, arg uintptr) uintptr {
		result, _, _ := purego.SyscallN(msgSend, obj, uintptr(objc.RegisterName(selector)), arg)
		return result
	}
	for i := uintptr(0); i < 3; i++ {
		if button := send(window, "standardWindowButton:", i); button != 0 {
			send(button, "setHidden:", 0)
		}
	}
}
