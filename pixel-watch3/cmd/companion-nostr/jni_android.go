//go:build android

package main

/*
#include <jni.h>
#include <stdlib.h>
void notifySignerAuth(JNIEnv *env, jobject owner, jlong id, char *url);
int isSignerCallActive(JNIEnv *env, jobject owner, jlong id);
*/
import "C"

import (
	"context"
	"encoding/json"
	"sync"
	"time"
	"unsafe"
)

var calls = struct {
	sync.Mutex
	cancel map[int64]context.CancelFunc
}{cancel: make(map[int64]context.CancelFunc)}

//export processNostr
func processNostr(env *C.JNIEnv, owner C.jobject, id C.jlong, raw *C.char, length C.int) *C.char {
	var req request
	if length > 16*1024 || json.Unmarshal(C.GoBytes(unsafe.Pointer(raw), length), &req) != nil {
		return C.CString(`{"error":"invalid_request"}`)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	calls.Lock()
	calls.cancel[int64(id)] = cancel
	calls.Unlock()
	defer func() {
		cancel()
		calls.Lock()
		delete(calls.cancel, int64(id))
		calls.Unlock()
	}()
	if C.isSignerCallActive(env, owner, id) == 0 {
		return C.CString(`{"error":"cancelled"}`)
	}
	auth := func(url string) {
		value := C.CString(url)
		defer C.free(unsafe.Pointer(value))
		C.notifySignerAuth(env, owner, id, value)
	}
	out, _ := json.Marshal(run(ctx, req, auth))
	return C.CString(string(out))
}

//export cancelNostr
func cancelNostr(id C.jlong) {
	calls.Lock()
	defer calls.Unlock()
	if cancel := calls.cancel[int64(id)]; cancel != nil {
		cancel()
	}
}
