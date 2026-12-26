#import <Cocoa/Cocoa.h>

int tasktoAsk(const char *title, const char *text, const char *yes, const char *no) {
	@autoreleasepool {
		NSAlert *alert = [[NSAlert alloc] init];
		alert.messageText = @(title);
		alert.informativeText = @(text);
		[alert addButtonWithTitle:@(yes)];
		[alert addButtonWithTitle:@(no)].keyEquivalent = @"\033";
		alert.window.preventsApplicationTerminationWhenModal = NO;
		[NSApp activateIgnoringOtherApps:YES];
		return [alert runModal] == NSAlertFirstButtonReturn;
	}
}

int tasktoPersonQuits(void) {
	@autoreleasepool {
		const AEKeyword reason = 'why?';
		NSAppleEventDescriptor *event = NSAppleEventManager.sharedAppleEventManager.currentAppleEvent;
		if (!event || event.eventClass != kCoreEventClass || event.eventID != kAEQuitApplication) return 0;
		return ![event attributeDescriptorForKeyword:reason] && ![event paramDescriptorForKeyword:reason];
	}
}

char *tasktoLanguages(void) {
	@autoreleasepool {
		return strdup([NSLocale.preferredLanguages componentsJoinedByString:@","].UTF8String ?: "");
	}
}
