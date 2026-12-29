//go:build linux && gtk3

package main

/*
#cgo pkg-config: gtk+-3.0 webkit2gtk-4.1
#include <stdlib.h>
#include <gtk/gtk.h>
#include <webkit2/webkit2.h>
#include "drop_linux.h"
#include "window_pair_linux.h"

extern int tasktoStays(char *uri);
extern int tasktoReplacesPage(char *uri);
extern int tasktoOutside(char *uri);
extern void tasktoControl(void);
extern void tasktoLoaded(void);

static GtkWidget *taskto_window;

static void taskto_open_outside(WebKitNavigationAction *action, char *uri) {
	if (webkit_navigation_action_is_user_gesture(action) && tasktoOutside(uri))
		gtk_show_uri_on_window(GTK_WINDOW(taskto_window), uri, GDK_CURRENT_TIME, NULL);
}

static void taskto_open_new(WebKitWebView *view, WebKitNavigationAction *action) {
	char *uri = (char *)webkit_uri_request_get_uri(webkit_navigation_action_get_request(action));
	if (tasktoReplacesPage(uri)) webkit_web_view_load_uri(view, uri);
	else taskto_open_outside(action, uri);
}

static GtkWidget *taskto_create(WebKitWebView *view, WebKitNavigationAction *action, gpointer data) {
	taskto_open_new(view, action);
	return NULL;
}

static gboolean taskto_decide(WebKitWebView *view, WebKitPolicyDecision *decision, WebKitPolicyDecisionType type, gpointer data) {
	if (type == WEBKIT_POLICY_DECISION_TYPE_RESPONSE) {
		WebKitResponsePolicyDecision *response = WEBKIT_RESPONSE_POLICY_DECISION(decision);
		char *from = (char *)webkit_uri_request_get_uri(webkit_response_policy_decision_get_request(response));
		if (tasktoStays(from)) return FALSE;
		webkit_policy_decision_ignore(decision);
		return TRUE;
	}
	WebKitNavigationAction *action = webkit_navigation_policy_decision_get_navigation_action(WEBKIT_NAVIGATION_POLICY_DECISION(decision));
	char *uri = (char *)webkit_uri_request_get_uri(webkit_navigation_action_get_request(action));
	if (type == WEBKIT_POLICY_DECISION_TYPE_NEW_WINDOW_ACTION) taskto_open_new(view, action);
	else if (tasktoStays(uri)) return FALSE;
	else {
		taskto_ask_to_pair(view, action);
		taskto_open_outside(action, uri);
	}
	webkit_policy_decision_ignore(decision);
	return TRUE;
}

static gboolean taskto_ask(const char *question) {
	GtkWidget *dialog = gtk_message_dialog_new(GTK_WINDOW(taskto_window), GTK_DIALOG_MODAL, GTK_MESSAGE_QUESTION, GTK_BUTTONS_YES_NO, "%s", question);
	int answer = gtk_dialog_run(GTK_DIALOG(dialog));
	gtk_widget_destroy(dialog);
	return answer == GTK_RESPONSE_YES;
}

static gboolean taskto_permission(WebKitWebView *view, WebKitPermissionRequest *request, gpointer data) {
	gboolean allowed = FALSE;
	if (WEBKIT_IS_USER_MEDIA_PERMISSION_REQUEST(request)) {
		WebKitUserMediaPermissionRequest *media = WEBKIT_USER_MEDIA_PERMISSION_REQUEST(request);
		allowed = webkit_user_media_permission_is_for_audio_device(media) && !webkit_user_media_permission_is_for_video_device(media) &&
			taskto_ask("Let this taskto server use your microphone?");
	} else if (WEBKIT_IS_NOTIFICATION_PERMISSION_REQUEST(request)) {
		allowed = taskto_ask("Let this taskto server show notifications?");
	}
	if (allowed) webkit_permission_request_allow(request);
	else webkit_permission_request_deny(request);
	return TRUE;
}

static void taskto_changed(WebKitWebView *view, WebKitLoadEvent event, gpointer data) {
	if (event == WEBKIT_LOAD_FINISHED) tasktoLoaded();
}

static gboolean taskto_raise(gpointer data) {
	if (taskto_window) gtk_window_present(GTK_WINDOW(taskto_window));
	return G_SOURCE_REMOVE;
}

static gboolean taskto_close(gpointer data) {
	if (taskto_window) gtk_widget_destroy(taskto_window);
	return G_SOURCE_REMOVE;
}

static void taskto_post(int raise) { g_idle_add(raise ? taskto_raise : taskto_close, NULL); }

static void taskto_gone(GtkWidget *window, gpointer data) {
	taskto_window = NULL;
	gtk_main_quit();
}

static void taskto_control(GtkButton *button, gpointer data) { tasktoControl(); }

static void taskto_frame(const char *title, const char *control) {
	GtkWidget *bar = gtk_header_bar_new();
	GtkWidget *button = gtk_button_new_with_label(control);
	gtk_header_bar_set_title(GTK_HEADER_BAR(bar), title);
	gtk_header_bar_set_show_close_button(GTK_HEADER_BAR(bar), TRUE);
	gtk_widget_set_focus_on_click(button, FALSE);
	g_signal_connect(button, "clicked", G_CALLBACK(taskto_control), NULL);
	gtk_header_bar_pack_end(GTK_HEADER_BAR(bar), button);
	gtk_window_set_titlebar(GTK_WINDOW(taskto_window), bar);
}

static int taskto_host(const char *server, const char *title, const char *data, const char *cache, const char *cookies, const char *control, const char *drops, const char *page_drops) {
	if (!gtk_init_check(NULL, NULL)) return 0;
	WebKitWebsiteDataManager *store = webkit_website_data_manager_new("base-data-directory", data, "base-cache-directory", cache, NULL);
	WebKitWebContext *context = webkit_web_context_new_with_website_data_manager(store);
	webkit_web_context_set_sandbox_enabled(context, TRUE);
	webkit_cookie_manager_set_persistent_storage(webkit_web_context_get_cookie_manager(context), cookies, WEBKIT_COOKIE_PERSISTENT_STORAGE_SQLITE);
	WebKitWebView *view = WEBKIT_WEB_VIEW(webkit_web_view_new_with_context(context));
	webkit_settings_set_enable_media_stream(webkit_web_view_get_settings(view), TRUE);
	g_signal_connect(view, "decide-policy", G_CALLBACK(taskto_decide), NULL);
	g_signal_connect(view, "load-changed", G_CALLBACK(taskto_changed), NULL);
	g_signal_connect(view, "create", G_CALLBACK(taskto_create), NULL);
	g_signal_connect(view, "permission-request", G_CALLBACK(taskto_permission), NULL);
	taskto_take_drops(view, drops, page_drops);
	taskto_take_pastes(view);
	taskto_ready_to_pair(view);
	taskto_window = gtk_window_new(GTK_WINDOW_TOPLEVEL);
	gtk_window_set_title(GTK_WINDOW(taskto_window), title);
	gtk_window_set_default_size(GTK_WINDOW(taskto_window), 1280, 860);
	taskto_frame(title, control);
	gtk_container_add(GTK_CONTAINER(taskto_window), GTK_WIDGET(view));
	g_signal_connect(taskto_window, "destroy", G_CALLBACK(taskto_gone), NULL);
	webkit_web_view_load_uri(view, server);
	gtk_widget_show_all(taskto_window);
	gtk_widget_grab_focus(GTK_WIDGET(view));
	gtk_main();
	return 1;
}
*/
import "C"

import (
	"errors"
	"path/filepath"
	"unsafe"
)

var (
	shown windowPolicy
	frame frameControl
)

//export tasktoControl
func tasktoControl() { frame.press() }

//export tasktoStays
func tasktoStays(uri *C.char) C.int { return cBool(shown.stays(C.GoString(uri))) }

//export tasktoReplacesPage
func tasktoReplacesPage(uri *C.char) C.int { return cBool(shown.replacesPage(C.GoString(uri))) }

//export tasktoOutside
func tasktoOutside(uri *C.char) C.int { return cBool(opensOutside(C.GoString(uri))) }

func cBool(yes bool) C.int {
	if yes {
		return 1
	}
	return 0
}

func raiseWindow() { C.taskto_post(1) }

func closeWindow() { C.taskto_post(0) }

func hostWindow(policy windowPolicy, dir string, control frameControl) error {
	if err := sandboxStarts(); err != nil {
		return err
	}
	shown, frame = policy, control
	given := []string{policy.server, policy.title(), filepath.Join(dir, "data"), filepath.Join(dir, "cache"), filepath.Join(dir, "cookies.sqlite"), control.label, dropScript, dropPageScript}
	text := make([]*C.char, len(given))
	for i, s := range given {
		text[i] = C.CString(s)
		defer C.free(unsafe.Pointer(text[i]))
	}
	if C.taskto_host(text[0], text[1], text[2], text[3], text[4], text[5], text[6], text[7]) == 0 {
		return errors.New("there is no display to open the taskto window on")
	}
	return nil
}
