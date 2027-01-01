package main

// #cgo LDFLAGS: -llog
// #include <android/log.h>
// #include <stdlib.h>
import "C"

import (
	"encoding/json"
	"log"
	"net"
	"sync"
	"unsafe"
)

// The functions here are called from jni_android.c, for the Kotlin class Native.

var (
	phoneMu sync.Mutex
	phone   *phoneApp
)

type logcat struct{}

func (logcat) Write(line []byte) (int, error) {
	tag, text := C.CString("Intercom"), C.CString(string(line))
	defer C.free(unsafe.Pointer(tag))
	defer C.free(unsafe.Pointer(text))
	C.__android_log_write(C.ANDROID_LOG_INFO, tag, text)
	return len(line), nil
}

func currentPhone() *phoneApp {
	phoneMu.Lock()
	defer phoneMu.Unlock()
	return phone
}

// goStart returns the page's connection as JSON, or an error.
//
//export goStart
func goStart(dir *C.char) *C.char {
	phoneMu.Lock()
	defer phoneMu.Unlock()
	if phone == nil {
		log.SetFlags(0)
		log.SetOutput(logcat{})
		a, err := startApp(C.GoString(dir))
		if err != nil {
			out, _ := json.Marshal(map[string]string{"error": err.Error()})
			return C.CString(string(out))
		}
		phone = a
	}
	out, _ := json.Marshal(map[string]string{"url": phone.socketURL(), "code": phone.config.AccessCode})
	return C.CString(string(out))
}

//export goNetwork
func goNetwork(ip, name *C.char, index C.int) {
	a := currentPhone()
	if a == nil {
		return
	}
	iface := &net.Interface{Index: int(index), Name: C.GoString(name), MTU: 1500, Flags: net.FlagUp | net.FlagMulticast | net.FlagRunning}
	if err := a.setNetwork(C.GoString(ip), iface); err != nil {
		log.Printf("starting on %s: %v", C.GoString(ip), err)
	}
}

// goNextEvent waits for an event.
//
//export goNextEvent
func goNextEvent() *C.char {
	a := currentPhone()
	if a == nil {
		return nil
	}
	return C.CString(string(<-a.events))
}

//export goDecline
func goDecline() {
	if a := currentPhone(); a != nil {
		a.decline()
	}
}
