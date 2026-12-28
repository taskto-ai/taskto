#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include "_cgo_export.h"
#include "window_pair_darwin.h"

@interface TasktoHost : NSObject <NSApplicationDelegate, WKNavigationDelegate, WKUIDelegate, WKDownloadDelegate>
@property(strong) NSWindow *window;
@property(strong) WKWebView *view;
@end

static TasktoHost *host;

static BOOL stays(NSURL *url) { return url && tasktoStays((char *)url.absoluteString.UTF8String); }

static void openOutside(NSURL *url) {
	if (url && tasktoOutside((char *)url.absoluteString.UTF8String)) [NSWorkspace.sharedWorkspace openURL:url];
}

@implementation TasktoHost

- (void)yieldToApp {
	if (@available(macOS 14.0, *)) {
		NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:getppid()];
		if (app) [NSApplication.sharedApplication yieldActivationToApplication:app];
	}
}

- (void)pressControl:(id)sender {
	[self yieldToApp];
	tasktoControl();
}

- (void)pressSignIn:(id)sender {
	[self yieldToApp];
	tasktoSignIn();
}

- (BOOL)applicationShouldTerminateAfterLastWindowClosed:(NSApplication *)app { return YES; }

- (void)webView:(WKWebView *)view decidePolicyForNavigationAction:(WKNavigationAction *)action decisionHandler:(void (^)(WKNavigationActionPolicy))decide {
	NSURL *url = action.request.URL;
	if (!stays(url)) {
		tasktoAskToPair(view, action);
		if (action.navigationType == WKNavigationTypeLinkActivated && action.buttonNumber) openOutside(url);
		decide(WKNavigationActionPolicyCancel);
		return;
	}
	decide(action.shouldPerformDownload ? WKNavigationActionPolicyDownload : WKNavigationActionPolicyAllow);
}

- (void)webView:(WKWebView *)view decidePolicyForNavigationResponse:(WKNavigationResponse *)response decisionHandler:(void (^)(WKNavigationResponsePolicy))decide {
	if (!stays(response.response.URL)) {
		decide(WKNavigationResponsePolicyCancel);
		return;
	}
	NSString *how = nil;
	if ([response.response isKindOfClass:NSHTTPURLResponse.class]) how = [(NSHTTPURLResponse *)response.response valueForHTTPHeaderField:@"Content-Disposition"];
	BOOL attached = [how.lowercaseString hasPrefix:@"attachment"];
	decide(response.canShowMIMEType && !attached ? WKNavigationResponsePolicyAllow : WKNavigationResponsePolicyDownload);
}

- (void)webView:(WKWebView *)view didFinishNavigation:(WKNavigation *)navigation { tasktoLoaded(); }

- (void)webView:(WKWebView *)view navigationAction:(WKNavigationAction *)action didBecomeDownload:(WKDownload *)download { download.delegate = self; }

- (void)webView:(WKWebView *)view navigationResponse:(WKNavigationResponse *)response didBecomeDownload:(WKDownload *)download { download.delegate = self; }

- (void)download:(WKDownload *)download decideDestinationUsingResponse:(NSURLResponse *)response suggestedFilename:(NSString *)name completionHandler:(void (^)(NSURL *))decide {
	NSSavePanel *panel = [NSSavePanel savePanel];
	panel.nameFieldStringValue = name.lastPathComponent;
	[panel beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse answer) {
		if (answer != NSModalResponseOK) {
			decide(nil);
			return;
		}
		[NSFileManager.defaultManager removeItemAtURL:panel.URL error:nil];
		decide(panel.URL);
	}];
}

- (WKWebView *)webView:(WKWebView *)view createWebViewWithConfiguration:(WKWebViewConfiguration *)configuration forNavigationAction:(WKNavigationAction *)action windowFeatures:(WKWindowFeatures *)features {
	NSURL *url = action.request.URL;
	if (url && tasktoReplacesPage((char *)url.absoluteString.UTF8String)) [view loadRequest:[NSURLRequest requestWithURL:url]];
	else openOutside(url);
	return nil;
}

- (void)webView:(WKWebView *)view runOpenPanelWithParameters:(WKOpenPanelParameters *)parameters initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(NSArray<NSURL *> *))done {
	NSOpenPanel *panel = [NSOpenPanel openPanel];
	panel.allowsMultipleSelection = parameters.allowsMultipleSelection;
	panel.canChooseDirectories = parameters.allowsDirectories;
	[panel beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse answer) { done(answer == NSModalResponseOK ? panel.URLs : nil); }];
}

- (void)ask:(NSString *)text cancel:(BOOL)cancel done:(void (^)(BOOL))done {
	NSAlert *alert = [NSAlert new];
	alert.messageText = text;
	[alert addButtonWithTitle:@"OK"];
	if (cancel) [alert addButtonWithTitle:@"Cancel"];
	[alert beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse answer) { done(answer == NSAlertFirstButtonReturn); }];
}

- (void)webView:(WKWebView *)view runJavaScriptAlertPanelWithMessage:(NSString *)message initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(void))done {
	[self ask:message cancel:NO done:^(BOOL yes) { done(); }];
}

- (void)webView:(WKWebView *)view runJavaScriptConfirmPanelWithMessage:(NSString *)message initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(BOOL))done {
	[self ask:message cancel:YES done:done];
}

- (void)webView:(WKWebView *)view requestMediaCapturePermissionForOrigin:(WKSecurityOrigin *)origin initiatedByFrame:(WKFrameInfo *)frame type:(WKMediaCaptureType)type decisionHandler:(void (^)(WKPermissionDecision))decide {
	BOOL described = [NSBundle.mainBundle objectForInfoDictionaryKey:@"NSMicrophoneUsageDescription"] != nil;
	decide(type == WKMediaCaptureTypeMicrophone && described ? WKPermissionDecisionPrompt : WKPermissionDecisionDeny);
}

@end

static NSMenu *menuBar(NSString *control) {
	NSMenu *bar = [NSMenu new];
	NSMenuItem *app = [bar addItemWithTitle:@"" action:nil keyEquivalent:@""];
	app.submenu = [NSMenu new];
	[app.submenu addItemWithTitle:control action:@selector(pressControl:) keyEquivalent:@""].target = host;
	[app.submenu addItemWithTitle:@"Close taskto window" action:@selector(terminate:) keyEquivalent:@"q"];
	NSMenuItem *edit = [bar addItemWithTitle:@"" action:nil keyEquivalent:@""];
	edit.submenu = [[NSMenu alloc] initWithTitle:@"Edit"];
	[edit.submenu addItemWithTitle:@"Undo" action:@selector(undo:) keyEquivalent:@"z"];
	[edit.submenu addItemWithTitle:@"Redo" action:@selector(redo:) keyEquivalent:@"Z"];
	[edit.submenu addItemWithTitle:@"Cut" action:@selector(cut:) keyEquivalent:@"x"];
	[edit.submenu addItemWithTitle:@"Copy" action:@selector(copy:) keyEquivalent:@"c"];
	[edit.submenu addItemWithTitle:@"Paste" action:@selector(paste:) keyEquivalent:@"v"];
	[edit.submenu addItemWithTitle:@"Select All" action:@selector(selectAll:) keyEquivalent:@"a"];
	return bar;
}

static NSTitlebarAccessoryViewController *frameControl(NSString *control, SEL action) {
	NSButton *button = [NSButton buttonWithTitle:control target:host action:action];
	button.controlSize = NSControlSizeSmall;
	button.font = [NSFont systemFontOfSize:[NSFont systemFontSizeForControlSize:NSControlSizeSmall]];
	button.refusesFirstResponder = YES;
	[button sizeToFit];
	NSView *place = [[NSView alloc] initWithFrame:NSMakeRect(0, 0, NSWidth(button.frame) + 8, NSHeight(button.frame))];
	[place addSubview:button];
	NSTitlebarAccessoryViewController *accessory = [NSTitlebarAccessoryViewController new];
	accessory.view = place;
	accessory.layoutAttribute = NSLayoutAttributeTrailing;
	return accessory;
}

void tasktoHost(const char *server, const char *title, const char *label) {
	@autoreleasepool {
		NSString *control = [NSString stringWithUTF8String:label];
		NSApplication *app = NSApplication.sharedApplication;
		[app setActivationPolicy:NSApplicationActivationPolicyRegular];
		host = [TasktoHost new];
		app.delegate = host;
		app.mainMenu = menuBar(control);
		NSRect frame = NSMakeRect(0, 0, 1280, 860);
		host.window = [[NSWindow alloc] initWithContentRect:frame styleMask:NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable backing:NSBackingStoreBuffered defer:NO];
		host.window.releasedWhenClosed = NO;
		host.window.title = [NSString stringWithUTF8String:title];
		[host.window addTitlebarAccessoryViewController:frameControl(control, @selector(pressControl:))];
		WKWebViewConfiguration *configuration = [WKWebViewConfiguration new];
		tasktoReadyToPair(configuration);
		configuration.preferences.javaScriptCanOpenWindowsAutomatically = NO;
		host.view = [[WKWebView alloc] initWithFrame:frame configuration:configuration];
		host.view.navigationDelegate = host;
		host.view.UIDelegate = host;
		host.window.contentView = host.view;
		[host.window center];
		[host.window makeKeyAndOrderFront:nil];
		[app activateIgnoringOtherApps:YES];
		[host.view loadRequest:[NSURLRequest requestWithURL:[NSURL URLWithString:[NSString stringWithUTF8String:server]]]];
		[app run];
	}
}

void tasktoPost(int raise) {
	dispatch_async(dispatch_get_main_queue(), ^{
		if (!raise) {
			[NSApplication.sharedApplication terminate:nil];
			return;
		}
		[host.window makeKeyAndOrderFront:nil];
		[NSApplication.sharedApplication activateIgnoringOtherApps:YES];
	});
}

void tasktoOpen(const char *address) {
	NSURL *url = [NSURL URLWithString:[NSString stringWithUTF8String:address]];
	dispatch_async(dispatch_get_main_queue(), ^{
		if (url) [host.view loadRequest:[NSURLRequest requestWithURL:url]];
	});
}

void tasktoRun(const char *text) {
	NSString *script = [NSString stringWithUTF8String:text];
	dispatch_async(dispatch_get_main_queue(), ^{
		[host.view evaluateJavaScript:script inFrame:nil inContentWorld:WKContentWorld.defaultClientWorld completionHandler:nil];
	});
}

void tasktoOffer(const char *label) {
	NSString *signIn = [NSString stringWithUTF8String:label];
	dispatch_async(dispatch_get_main_queue(), ^{
		if (!host.window) return;
		[host.window addTitlebarAccessoryViewController:frameControl(signIn, @selector(pressSignIn:))];
		NSMenu *menu = [NSApplication.sharedApplication.mainMenu itemAtIndex:0].submenu;
		[menu insertItemWithTitle:signIn action:@selector(pressSignIn:) keyEquivalent:@"" atIndex:1].target = host;
	});
}
