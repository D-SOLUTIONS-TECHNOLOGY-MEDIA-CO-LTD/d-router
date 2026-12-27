//go:build !purego && !server

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>
#import <Carbon/Carbon.h>

static bool atLogin = false;

static void watchLaunch(void) {
	[[NSNotificationCenter defaultCenter] addObserverForName:NSApplicationDidFinishLaunchingNotification
		object:nil queue:nil usingBlock:^(NSNotification *n) {
		NSAppleEventDescriptor *e = [[NSAppleEventManager sharedAppleEventManager] currentAppleEvent];
		atLogin = e != nil && e.eventID == kAEOpenApplication &&
			[e paramDescriptorForKeyword:keyAEPropData].enumCodeValue == keyAELaunchedAsLogInItem;
	}];
}

static bool launchedAtLogin(void) { return atLogin; }

// At a logout, a restart or a shutdown the quit event has a reason.
static bool quitBySystem(void) {
	const AEKeyword reason = 'why?'; // kAEQuitReason
	NSAppleEventDescriptor *e = [[NSAppleEventManager sharedAppleEventManager] currentAppleEvent];
	if (e == nil || e.eventClass != kCoreEventClass || e.eventID != kAEQuitApplication) return false;
	return [e attributeDescriptorForKeyword:reason] != nil || [e paramDescriptorForKeyword:reason] != nil;
}

static void showInDock(bool shown) {
	dispatch_block_t set = ^{
		[NSApp setActivationPolicy:shown ? NSApplicationActivationPolicyRegular : NSApplicationActivationPolicyAccessory];
		if (shown) [NSApp activateIgnoringOtherApps:YES];
	};
	if ([NSThread isMainThread]) set(); else dispatch_sync(dispatch_get_main_queue(), set);
}

// While D-Router serves, macOS must not slow it down in the background (App Nap). The
// computer can still go to sleep.
static void setServing(bool serving) {
	dispatch_async(dispatch_get_main_queue(), ^{
		static id<NSObject> activity = nil;
		NSProcessInfo *info = [NSProcessInfo processInfo];
		if (serving && activity == nil) {
			activity = [info beginActivityWithOptions:NSActivityUserInitiatedAllowingIdleSystemSleep reason:@"Answers requests of coding tools"];
		} else if (!serving && activity != nil) {
			[info endActivity:activity];
			activity = nil;
		}
	});
}

static bool prefersVietnamese(void) { return [[NSLocale preferredLanguages].firstObject hasPrefix:@"vi"]; }
*/
import "C"

// watchLaunch must run before the app does: Wails delivers its own launch event too late
// to read the Apple event.
func watchLaunch() { C.watchLaunch() }

// launchedAtLogin reports false if that is not known. It needs the main thread.
func launchedAtLogin() bool { return bool(C.launchedAtLogin()) }

// quitBySystem is for the moment when the app is asked to quit, on the main thread.
func quitBySystem() bool { return bool(C.quitBySystem()) }

func showInDock(shown bool)   { C.showInDock(C.bool(shown)) }
func setServing(serving bool) { C.setServing(C.bool(serving)) }

func systemLanguage() string {
	if bool(C.prefersVietnamese()) {
		return "vi"
	}
	return "en"
}
