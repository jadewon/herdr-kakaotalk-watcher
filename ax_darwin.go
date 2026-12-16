package main

// The macOS side of a reply: the Accessibility C API (AXUIElement*) and
// NSRunningApplication (to find the app's pid), called in this process. macOS
// checks this process's own Accessibility grant and nothing else. Every AX call is
// bounded by the messaging timeout set on the system-wide element and on the app's
// element. Nothing here activates an app, raises a window or posts a key or mouse
// event; the only writes are an attribute value and an action on one element.
//
// Element handles stay on the C side as retained AXUIElementRefs; Go keeps only
// their address (uintptr) and the session releases them all in close().

/*
#cgo CFLAGS: -x objective-c -Wno-deprecated-declarations
#cgo LDFLAGS: -framework ApplicationServices -framework CoreFoundation -framework AppKit
#include <stdlib.h>
#include <stdint.h>
#import <AppKit/AppKit.h>
#include <ApplicationServices/ApplicationServices.h>

enum { KW_OK = 0, KW_ABSENT = 1, KW_FAILED = 2 };

// An attribute the element does not have (or no AX support at all) is absent;
// anything else that is not success (a timeout, a vanished element) is a failed read.
static int kw_status(AXError e) {
	switch (e) {
	case kAXErrorSuccess: return KW_OK;
	case kAXErrorNoValue:
	case kAXErrorAttributeUnsupported:
	case kAXErrorNotImplemented: return KW_ABSENT;
	default: return KW_FAILED;
	}
}

static CFStringRef kw_cf(const char *s) { return CFStringCreateWithCString(NULL, s, kCFStringEncodingUTF8); }

// AXIsProcessTrusted only: the WithOptions variant can open a system dialog.
static int kw_trusted(void) { return AXIsProcessTrusted() ? 1 : 0; }

static void kw_global_timeout(float seconds) {
	AXUIElementRef sys = AXUIElementCreateSystemWide();
	if (sys) { AXUIElementSetMessagingTimeout(sys, seconds); CFRelease(sys); }
}

// A fresh lookup on every call: the watcher runs for days, the app restarts.
static int kw_pid_for_bundle(const char *bundle) {
	@autoreleasepool {
		NSString *b = [NSString stringWithUTF8String:bundle];
		for (NSRunningApplication *a in [NSRunningApplication runningApplicationsWithBundleIdentifier:b]) {
			if (!a.terminated) return (int)a.processIdentifier;
		}
		return 0;
	}
}

static uintptr_t kw_app_element(int pid, float seconds) {
	AXUIElementRef e = AXUIElementCreateApplication((pid_t)pid);
	if (e) AXUIElementSetMessagingTimeout(e, seconds);
	return (uintptr_t)e;
}

static void kw_release(uintptr_t r) { if (r) CFRelease((CFTypeRef)r); }

// A text attribute as UTF-8 bytes (malloc'd, *n long). A value that is not text is absent.
static char *kw_copy_string(uintptr_t el, const char *attr, long *n, int *status) {
	CFStringRef name = kw_cf(attr);
	CFTypeRef v = NULL;
	AXError e = AXUIElementCopyAttributeValue((AXUIElementRef)el, name, &v);
	CFRelease(name);
	*n = 0;
	*status = kw_status(e);
	if (e != kAXErrorSuccess) return NULL;
	char *out = NULL;
	if (v && CFGetTypeID(v) == CFStringGetTypeID()) {
		CFStringRef s = (CFStringRef)v;
		CFRange all = CFRangeMake(0, CFStringGetLength(s));
		CFIndex used = 0;
		CFStringGetBytes(s, all, kCFStringEncodingUTF8, 0, false, NULL, 0, &used);
		out = malloc(used + 1);
		if (out) {
			CFStringGetBytes(s, all, kCFStringEncodingUTF8, 0, false, (UInt8 *)out, used, NULL);
			*n = (long)used;
		} else {
			*status = KW_FAILED;
		}
	} else {
		*status = KW_ABSENT;
	}
	if (v) CFRelease(v);
	return out;
}

static int kw_copy_bool(uintptr_t el, const char *attr, int *val) {
	CFStringRef name = kw_cf(attr);
	CFTypeRef v = NULL;
	AXError e = AXUIElementCopyAttributeValue((AXUIElementRef)el, name, &v);
	CFRelease(name);
	int st = kw_status(e);
	if (e != kAXErrorSuccess) return st;
	if (v && CFGetTypeID(v) == CFBooleanGetTypeID()) {
		*val = CFBooleanGetValue((CFBooleanRef)v) ? 1 : 0;
	} else if (v && CFGetTypeID(v) == CFNumberGetTypeID()) {
		int i = 0;
		CFNumberGetValue((CFNumberRef)v, kCFNumberIntType, &i);
		*val = i != 0;
	} else {
		st = KW_ABSENT;
	}
	if (v) CFRelease(v);
	return st;
}

// An element-array attribute (AXChildren, AXWindows): retained handles, malloc'd array.
static uintptr_t *kw_copy_elements(uintptr_t el, const char *attr, int *count, int *status) {
	CFStringRef name = kw_cf(attr);
	CFTypeRef v = NULL;
	AXError e = AXUIElementCopyAttributeValue((AXUIElementRef)el, name, &v);
	CFRelease(name);
	*count = 0;
	*status = kw_status(e);
	if (e != kAXErrorSuccess) return NULL;
	uintptr_t *out = NULL;
	if (v && CFGetTypeID(v) == CFArrayGetTypeID()) {
		CFArrayRef a = (CFArrayRef)v;
		CFIndex n = CFArrayGetCount(a);
		out = malloc(sizeof(uintptr_t) * (n > 0 ? n : 1));
		if (!out) {
			*status = KW_FAILED;
		} else {
			int k = 0;
			for (CFIndex i = 0; i < n; i++) {
				CFTypeRef x = CFArrayGetValueAtIndex(a, i);
				if (x && CFGetTypeID(x) == AXUIElementGetTypeID()) {
					CFRetain(x);
					out[k++] = (uintptr_t)x;
				}
			}
			*count = k;
		}
	} else {
		*status = KW_ABSENT;
	}
	if (v) CFRelease(v);
	return out;
}

static int kw_set_string(uintptr_t el, const char *attr, const char *bytes, long n) {
	CFStringRef v = CFStringCreateWithBytes(NULL, (const UInt8 *)bytes, n, kCFStringEncodingUTF8, false);
	if (!v) return 0;
	CFStringRef name = kw_cf(attr);
	AXError e = AXUIElementSetAttributeValue((AXUIElementRef)el, name, v);
	CFRelease(name);
	CFRelease(v);
	return e == kAXErrorSuccess;
}

// Whether the attribute can be set (AXUIElementIsAttributeSettable).
static int kw_settable(uintptr_t el, const char *attr, int *val) {
	CFStringRef name = kw_cf(attr);
	Boolean b = false;
	AXError e = AXUIElementIsAttributeSettable((AXUIElementRef)el, name, &b);
	CFRelease(name);
	*val = (e == kAXErrorSuccess && b) ? 1 : 0;
	return kw_status(e);
}

// Whether the element offers the action (AXUIElementCopyActionNames).
static int kw_has_action(uintptr_t el, const char *action, int *val) {
	CFArrayRef names = NULL;
	AXError e = AXUIElementCopyActionNames((AXUIElementRef)el, &names);
	*val = 0;
	int st = kw_status(e);
	if (e != kAXErrorSuccess) return st;
	if (names && CFGetTypeID(names) == CFArrayGetTypeID()) {
		CFStringRef want = kw_cf(action);
		*val = CFArrayContainsValue(names, CFRangeMake(0, CFArrayGetCount(names)), want) ? 1 : 0;
		CFRelease(want);
	} else {
		st = KW_ABSENT;
	}
	if (names) CFRelease(names);
	return st;
}

// The action's AXError as the app returned it: KakaoTalk's send button answers
// AXPress with kAXErrorFailure and sends anyway, so the caller decides by what it
// sees afterwards, not by this code.
static int kw_perform(uintptr_t el, const char *action) {
	CFStringRef name = kw_cf(action);
	AXError e = AXUIElementPerformAction((AXUIElementRef)el, name);
	CFRelease(name);
	return (int)e;
}

static int kw_equal(uintptr_t a, uintptr_t b) {
	return a && b && CFEqual((CFTypeRef)a, (CFTypeRef)b) ? 1 : 0;
}
*/
import "C"

import (
	"sync"
	"time"
	"unsafe"
)

// cgSystem is one session (a send or a dump) against the live system. Every
// element handle it hands out is released by close().
type cgSystem struct {
	mu   sync.Mutex
	refs []C.uintptr_t
}

func newCGSystem() *cgSystem {
	C.kw_global_timeout(C.float(axTimeout.Seconds()))
	return &cgSystem{}
}

func (s *cgSystem) keep(r C.uintptr_t) *cgElem {
	s.mu.Lock()
	s.refs = append(s.refs, r)
	s.mu.Unlock()
	return &cgElem{s: s, ref: r}
}

func (s *cgSystem) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.refs {
		C.kw_release(r)
	}
	s.refs = nil
}

func (s *cgSystem) trusted() bool { return C.kw_trusted() == 1 }

func (s *cgSystem) app(bundle string) (axElem, bool) {
	cb := C.CString(bundle)
	defer C.free(unsafe.Pointer(cb))
	pid := int(C.kw_pid_for_bundle(cb))
	if pid <= 0 {
		return nil, false
	}
	r := C.kw_app_element(C.int(pid), C.float(axTimeout.Seconds()))
	if r == 0 {
		return nil, false
	}
	return s.keep(r), true
}

func (s *cgSystem) sleep(d time.Duration) { time.Sleep(d) }
func (s *cgSystem) now() time.Time        { return time.Now() }

// cgElem is one retained AXUIElementRef of the session s.
type cgElem struct {
	s   *cgSystem
	ref C.uintptr_t
}

func readResult(st C.int) (bool, error) {
	switch st {
	case C.KW_OK:
		return true, nil
	case C.KW_ABSENT:
		return false, nil
	}
	return false, errAXRead
}

func (e *cgElem) str(attr string) (string, bool, error) {
	ca := C.CString(attr)
	defer C.free(unsafe.Pointer(ca))
	var n C.long
	var st C.int
	p := C.kw_copy_string(e.ref, ca, &n, &st)
	if p != nil {
		defer C.free(unsafe.Pointer(p))
	}
	ok, err := readResult(st)
	if !ok || p == nil {
		return "", false, err
	}
	return C.GoStringN(p, C.int(n)), true, nil
}

func (e *cgElem) flag(attr string) (bool, bool, error) {
	ca := C.CString(attr)
	defer C.free(unsafe.Pointer(ca))
	var v C.int
	ok, err := readResult(C.kw_copy_bool(e.ref, ca, &v))
	return ok && v == 1, ok, err
}

func (e *cgElem) elems(attr string) ([]axElem, error) {
	ca := C.CString(attr)
	defer C.free(unsafe.Pointer(ca))
	var n, st C.int
	p := C.kw_copy_elements(e.ref, ca, &n, &st)
	if p != nil {
		defer C.free(unsafe.Pointer(p))
	}
	if _, err := readResult(st); err != nil || p == nil {
		return nil, err
	}
	refs := unsafe.Slice((*C.uintptr_t)(unsafe.Pointer(p)), int(n))
	out := make([]axElem, 0, len(refs))
	for _, r := range refs {
		out = append(out, e.s.keep(r))
	}
	return out, nil
}

func (e *cgElem) settable(attr string) (bool, error) {
	ca := C.CString(attr)
	defer C.free(unsafe.Pointer(ca))
	var v C.int
	ok, err := readResult(C.kw_settable(e.ref, ca, &v))
	return ok && v == 1, err
}

func (e *cgElem) hasAction(action string) (bool, error) {
	ca := C.CString(action)
	defer C.free(unsafe.Pointer(ca))
	var v C.int
	ok, err := readResult(C.kw_has_action(e.ref, ca, &v))
	return ok && v == 1, err
}

func (e *cgElem) same(other axElem) bool {
	o, ok := other.(*cgElem)
	return ok && C.kw_equal(e.ref, o.ref) == 1
}

func (e *cgElem) set(attr, v string) bool {
	ca := C.CString(attr)
	defer C.free(unsafe.Pointer(ca))
	cv := C.CString(v)
	defer C.free(unsafe.Pointer(cv))
	return C.kw_set_string(e.ref, ca, cv, C.long(len(v))) == 1
}

func (e *cgElem) act(action string) int {
	ca := C.CString(action)
	defer C.free(unsafe.Pointer(ca))
	return int(C.kw_perform(e.ref, ca))
}
