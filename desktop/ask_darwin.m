#import <Cocoa/Cocoa.h>

int tasktoAsk(const char *title, const char *text, const char *yes, const char *no) {
	@autoreleasepool {
		NSAlert *alert = [[NSAlert alloc] init];
		alert.messageText = @(title);
		alert.informativeText = @(text);
		[alert addButtonWithTitle:@(yes)].keyEquivalent = @"";
		NSButton *safe = [alert addButtonWithTitle:@(no)];
		safe.keyEquivalent = @"\r";
		alert.window.preventsApplicationTerminationWhenModal = NO;
		[NSApp activateIgnoringOtherApps:YES];
		id keys = [NSEvent addLocalMonitorForEventsMatchingMask:NSEventMaskKeyDown handler:^NSEvent *(NSEvent *event) {
			if (![event.charactersIgnoringModifiers isEqualToString:@"\033"]) return event;
			[safe performClick:nil];
			return nil;
		}];
		NSModalResponse answer = [alert runModal];
		[NSEvent removeMonitor:keys];
		return answer == NSAlertFirstButtonReturn;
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
