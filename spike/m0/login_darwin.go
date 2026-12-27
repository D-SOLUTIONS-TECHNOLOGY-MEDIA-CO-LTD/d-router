//go:build !purego

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>
#import <Carbon/Carbon.h>

static int atLogin = -1; // -1: not known

static void watchLaunch(void) {
	[[NSNotificationCenter defaultCenter] addObserverForName:NSApplicationDidFinishLaunchingNotification
		object:nil queue:nil usingBlock:^(NSNotification *n) {
		NSAppleEventDescriptor *e = [[NSAppleEventManager sharedAppleEventManager] currentAppleEvent];
		if (e == nil) return;
		atLogin = e.eventID == kAEOpenApplication &&
			[e paramDescriptorForKeyword:keyAEPropData].enumCodeValue == keyAELaunchedAsLogInItem;
	}];
}

static int launchedAtLogin(void) { return atLogin; }

static int dockVisible(void) { return [NSApp activationPolicy] == NSApplicationActivationPolicyRegular; }
*/
import "C"

// watchLaunch must run before the app does: Wails delivers its own launch event too
// late to read the Apple event.
func watchLaunch() { C.watchLaunch() }

func launchedAtLogin() *bool {
	n := C.launchedAtLogin()
	if n < 0 {
		return nil
	}
	yes := n == 1
	return &yes
}

func dockVisible() bool { return C.dockVisible() == 1 }
