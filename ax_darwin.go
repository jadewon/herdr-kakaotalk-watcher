package main

// The macOS side of a reply: the Accessibility C API (AXUIElement*), CoreGraphics
// key and mouse events and NSRunningApplication, called in this process, as
// kakaocli does (Sources/KakaoCore/Automation/AXHelpers.swift). macOS checks this
// process's own Accessibility grant and nothing else. Every AX call is bounded by
// the messaging timeout set on the system-wide element and on the app's element.
//
// Element handles stay on the C side as retained AXUIElementRefs; Go keeps only
// their address (uintptr) and the session releases them all in close().

/*
#cgo CFLAGS: -x objective-c -Wno-deprecated-declarations
#cgo LDFLAGS: -framework ApplicationServices -framework CoreFoundation -framework CoreGraphics -framework AppKit
#include <stdlib.h>
#include <stdint.h>
#include <unistd.h>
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

// The app that has the keyboard, asked live through AX. NSWorkspace's
// frontmostApplication is updated by the main run loop, which this process does not run.
static int kw_focused_pid(int *pid) {
	AXUIElementRef sys = AXUIElementCreateSystemWide();
	if (!sys) return KW_FAILED;
	CFTypeRef v = NULL;
	AXError e = AXUIElementCopyAttributeValue(sys, kAXFocusedApplicationAttribute, &v);
	CFRelease(sys);
	if (e != kAXErrorSuccess) return KW_FAILED;
	int st = KW_FAILED;
	if (v && CFGetTypeID(v) == AXUIElementGetTypeID()) {
		pid_t p = 0;
		if (AXUIElementGetPid((AXUIElementRef)v, &p) == kAXErrorSuccess && p > 0) { *pid = (int)p; st = KW_OK; }
	}
	if (v) CFRelease(v);
	return st;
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

static uintptr_t kw_copy_element(uintptr_t el, const char *attr, int *status) {
	CFStringRef name = kw_cf(attr);
	CFTypeRef v = NULL;
	AXError e = AXUIElementCopyAttributeValue((AXUIElementRef)el, name, &v);
	CFRelease(name);
	*status = kw_status(e);
	if (e != kAXErrorSuccess) return 0;
	if (v && CFGetTypeID(v) == AXUIElementGetTypeID()) return (uintptr_t)v; // keeps the copy's retain
	if (v) CFRelease(v);
	*status = KW_ABSENT;
	return 0;
}

static int kw_frame(uintptr_t el, double *out) {
	CFTypeRef p = NULL, s = NULL;
	int st = kw_status(AXUIElementCopyAttributeValue((AXUIElementRef)el, kAXPositionAttribute, &p));
	if (st == KW_OK) st = kw_status(AXUIElementCopyAttributeValue((AXUIElementRef)el, kAXSizeAttribute, &s));
	if (st == KW_OK) {
		CGPoint pt;
		CGSize sz;
		if (p && s && CFGetTypeID(p) == AXValueGetTypeID() && CFGetTypeID(s) == AXValueGetTypeID() &&
			AXValueGetValue((AXValueRef)p, kAXValueTypeCGPoint, &pt) && AXValueGetValue((AXValueRef)s, kAXValueTypeCGSize, &sz)) {
			out[0] = pt.x; out[1] = pt.y; out[2] = sz.width; out[3] = sz.height;
		} else {
			st = KW_ABSENT;
		}
	}
	if (p) CFRelease(p);
	if (s) CFRelease(s);
	return st;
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

static int kw_set_bool(uintptr_t el, const char *attr, int b) {
	CFStringRef name = kw_cf(attr);
	AXError e = AXUIElementSetAttributeValue((AXUIElementRef)el, name, b ? kCFBooleanTrue : kCFBooleanFalse);
	CFRelease(name);
	return e == kAXErrorSuccess;
}

static int kw_set_rows(uintptr_t table, const char *attr, uintptr_t row) {
	const void *one[1] = {(const void *)row};
	CFArrayRef a = CFArrayCreate(NULL, one, 1, &kCFTypeArrayCallBacks);
	if (!a) return 0;
	CFStringRef name = kw_cf(attr);
	AXError e = AXUIElementSetAttributeValue((AXUIElementRef)table, name, a);
	CFRelease(name);
	CFRelease(a);
	return e == kAXErrorSuccess;
}

static int kw_perform(uintptr_t el, const char *action) {
	CFStringRef name = kw_cf(action);
	AXError e = AXUIElementPerformAction((AXUIElementRef)el, name);
	CFRelease(name);
	return e == kAXErrorSuccess;
}

// One key, with exactly the given modifier: a Shift the user holds must not turn
// Return into a new line.
static void kw_key(int code, int cmd) {
	CGEventRef d = CGEventCreateKeyboardEvent(NULL, (CGKeyCode)code, true);
	CGEventRef u = CGEventCreateKeyboardEvent(NULL, (CGKeyCode)code, false);
	CGEventFlags f = cmd ? kCGEventFlagMaskCommand : 0;
	if (d) { CGEventSetFlags(d, f); CGEventPost(kCGHIDEventTap, d); CFRelease(d); }
	if (u) { CGEventSetFlags(u, f); CGEventPost(kCGHIDEventTap, u); CFRelease(u); }
}

static void kw_click(double x, double y, int clicks) {
	CGPoint pt = CGPointMake(x, y);
	for (int n = 1; n <= clicks; n++) {
		CGEventType types[2] = {kCGEventLeftMouseDown, kCGEventLeftMouseUp};
		for (int i = 0; i < 2; i++) {
			CGEventRef ev = CGEventCreateMouseEvent(NULL, types[i], pt, kCGMouseButtonLeft);
			if (!ev) continue;
			CGEventSetIntegerValueField(ev, kCGMouseEventClickState, n);
			CGEventPost(kCGHIDEventTap, ev);
			CFRelease(ev);
			usleep(20000);
		}
	}
}

static void kw_scroll(double x, double y, int lines) {
	CGEventRef mv = CGEventCreateMouseEvent(NULL, kCGEventMouseMoved, CGPointMake(x, y), kCGMouseButtonLeft);
	if (mv) { CGEventPost(kCGHIDEventTap, mv); CFRelease(mv); }
	usleep(50000);
	CGEventRef ev = CGEventCreateScrollWheelEvent(NULL, kCGScrollEventUnitLine, 1, lines);
	if (ev) { CGEventPost(kCGHIDEventTap, ev); CFRelease(ev); }
}

// Bring an app to the front: NSRunningApplication's request, which recent macOS may
// decline for a background process, plus AXFrontmost on its element (what System
// Events' "set frontmost" did).
static int kw_activate(int pid, float seconds) {
	int ok = 0;
	@autoreleasepool {
		NSRunningApplication *a = [NSRunningApplication runningApplicationWithProcessIdentifier:(pid_t)pid];
		if (a) ok = [a activateWithOptions:NSApplicationActivateAllWindows] ? 1 : 0;
	}
	AXUIElementRef e = AXUIElementCreateApplication((pid_t)pid);
	if (e) {
		AXUIElementSetMessagingTimeout(e, seconds);
		if (AXUIElementSetAttributeValue(e, kAXFrontmostAttribute, kCFBooleanTrue) == kAXErrorSuccess) ok = 1;
		CFRelease(e);
	}
	return ok;
}

static int kw_launch(const char *bundle) {
	@autoreleasepool {
		NSURL *url = [[NSWorkspace sharedWorkspace] URLForApplicationWithBundleIdentifier:[NSString stringWithUTF8String:bundle]];
		if (!url) return 0;
		NSWorkspaceOpenConfiguration *c = [NSWorkspaceOpenConfiguration configuration];
		c.activates = YES;
		[[NSWorkspace sharedWorkspace] openApplicationAtURL:url configuration:c completionHandler:nil];
		return 1;
	}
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

func (s *cgSystem) app(bundle string) (axElem, int, bool) {
	cb := C.CString(bundle)
	defer C.free(unsafe.Pointer(cb))
	pid := int(C.kw_pid_for_bundle(cb))
	if pid <= 0 {
		return nil, 0, false
	}
	r := C.kw_app_element(C.int(pid), C.float(axTimeout.Seconds()))
	if r == 0 {
		return nil, 0, false
	}
	return s.keep(r), pid, true
}

func (s *cgSystem) focusedPID() (int, error) {
	var pid C.int
	if C.kw_focused_pid(&pid) != C.KW_OK {
		return 0, errAXRead
	}
	return int(pid), nil
}

func (s *cgSystem) launch(bundle string) bool {
	cb := C.CString(bundle)
	defer C.free(unsafe.Pointer(cb))
	return C.kw_launch(cb) == 1
}

func (s *cgSystem) activate(pid int) bool {
	return C.kw_activate(C.int(pid), C.float(axTimeout.Seconds())) == 1
}

func (s *cgSystem) key(code int, cmd bool) {
	c := 0
	if cmd {
		c = 1
	}
	C.kw_key(C.int(code), C.int(c))
}

func (s *cgSystem) click(x, y float64, clicks int) {
	C.kw_click(C.double(x), C.double(y), C.int(clicks))
}
func (s *cgSystem) scroll(x, y float64, lines int) {
	C.kw_scroll(C.double(x), C.double(y), C.int(lines))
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

func (e *cgElem) elem(attr string) (axElem, error) {
	ca := C.CString(attr)
	defer C.free(unsafe.Pointer(ca))
	var st C.int
	r := C.kw_copy_element(e.ref, ca, &st)
	if _, err := readResult(st); err != nil || r == 0 {
		return nil, err
	}
	return e.s.keep(r), nil
}

func (e *cgElem) frame() (axRect, error) {
	var f [4]C.double
	ok, err := readResult(C.kw_frame(e.ref, &f[0]))
	if err != nil {
		return axRect{}, err
	}
	if !ok {
		return axRect{}, errAXRead
	}
	return axRect{X: float64(f[0]), Y: float64(f[1]), W: float64(f[2]), H: float64(f[3])}, nil
}

func (e *cgElem) set(attr, v string) bool {
	ca := C.CString(attr)
	defer C.free(unsafe.Pointer(ca))
	cv := C.CString(v)
	defer C.free(unsafe.Pointer(cv))
	return C.kw_set_string(e.ref, ca, cv, C.long(len(v))) == 1
}

func (e *cgElem) setFlag(attr string, v bool) bool {
	ca := C.CString(attr)
	defer C.free(unsafe.Pointer(ca))
	b := 0
	if v {
		b = 1
	}
	return C.kw_set_bool(e.ref, ca, C.int(b)) == 1
}

func (e *cgElem) setRows(attr string, row axElem) bool {
	r, ok := row.(*cgElem)
	if !ok {
		return false
	}
	ca := C.CString(attr)
	defer C.free(unsafe.Pointer(ca))
	return C.kw_set_rows(e.ref, ca, r.ref) == 1
}

func (e *cgElem) perform(action string) bool {
	ca := C.CString(action)
	defer C.free(unsafe.Pointer(ca))
	return C.kw_perform(e.ref, ca) == 1
}
