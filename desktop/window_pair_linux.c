//go:build linux && gtk3

#include <stdlib.h>
#include <webkit2/webkit2.h>
#include "_cgo_export.h"
#include "window_pair_linux.h"

void taskto_ready_to_pair(WebKitWebView *view) {
	WebKitSettings *settings = webkit_web_view_get_settings(view);
	char *mark = tasktoWindowMark();
	char *agent = g_strdup_printf("%s %s", webkit_settings_get_user_agent(settings), mark);
	webkit_settings_set_user_agent(settings, agent);
	g_free(agent);
	free(mark);
}

static void answered(GObject *view, GAsyncResult *result, gpointer address) {
	JSCValue *value = webkit_web_view_evaluate_javascript_finish(WEBKIT_WEB_VIEW(view), result, NULL);
	const char *page = webkit_web_view_get_uri(WEBKIT_WEB_VIEW(view));
	if (value && page && jsc_value_is_boolean(value) && jsc_value_to_boolean(value)) tasktoPair(address, (char *)page);
	g_clear_object(&value);
	g_free(address);
}

void taskto_ask_to_pair(WebKitWebView *view, WebKitNavigationAction *action) {
	const char *address = webkit_uri_request_get_uri(webkit_navigation_action_get_request(action)), *page = webkit_web_view_get_uri(view);
	if (!page || webkit_navigation_action_get_navigation_type(action) != WEBKIT_NAVIGATION_TYPE_LINK_CLICKED ||
		!webkit_navigation_action_is_user_gesture(action) || webkit_navigation_action_is_redirect(action)) return;
	char *script = tasktoPressedScript((char *)address, (char *)page);
	if (*script) webkit_web_view_evaluate_javascript(view, script, -1, "taskto-app", NULL, NULL, answered, g_strdup(address));
	free(script);
}
