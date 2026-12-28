#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include "_cgo_export.h"
#include "window_pair_darwin.h"

static const NSTimeInterval keyCounts = 1;
static NSTimeInterval keyPressed = -keyCounts;

void tasktoReadyToPair(WKWebViewConfiguration *configuration) {
	char *mark = tasktoWindowMark();
	configuration.applicationNameForUserAgent = [NSString stringWithUTF8String:mark];
	free(mark);
	[NSEvent addLocalMonitorForEventsMatchingMask:NSEventMaskKeyDown handler:^(NSEvent *event) {
		if ([event.charactersIgnoringModifiers isEqualToString:@"\r"] || [event.charactersIgnoringModifiers isEqualToString:@"\x03"]) keyPressed = event.timestamp;
		return event;
	}];
}

static BOOL byPerson(WKNavigationAction *action) {
	return action.navigationType == WKNavigationTypeLinkActivated && action.sourceFrame.isMainFrame && action.targetFrame.isMainFrame &&
		(action.buttonNumber || NSProcessInfo.processInfo.systemUptime - keyPressed < keyCounts);
}

void tasktoAskToPair(WKWebView *view, WKNavigationAction *action) {
	NSString *address = action.request.URL.absoluteString, *page = view.URL.absoluteString;
	if (!address || !page || !byPerson(action)) return;
	char *text = tasktoPressedScript((char *)address.UTF8String, (char *)page.UTF8String);
	NSString *script = [NSString stringWithUTF8String:text];
	free(text);
	if (!script.length) return;
	[view evaluateJavaScript:script inFrame:nil inContentWorld:WKContentWorld.defaultClientWorld completionHandler:^(id pressed, NSError *error) {
		NSString *now = view.URL.absoluteString;
		if (error || !now || ![pressed isEqual:@YES]) return;
		[NSApplication.sharedApplication.delegate performSelector:@selector(yieldToApp)];
		tasktoPair((char *)address.UTF8String, (char *)now.UTF8String);
	}];
}
