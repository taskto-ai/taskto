//go:build linux && gtk3

package main

/*
#cgo pkg-config: gtk+-3.0 webkit2gtk-4.1
#include <stdlib.h>
#include <gtk/gtk.h>
#include <webkit2/webkit2.h>

extern void tasktoSignIn(void);

static GtkWindow *taskto_shown(void) {
	GtkWindow *found = NULL;
	GList *all = gtk_window_list_toplevels();
	for (GList *one = all; one; one = one->next)
		if (WEBKIT_IS_WEB_VIEW(gtk_bin_get_child(GTK_BIN(one->data)))) found = GTK_WINDOW(one->data);
	g_list_free(all);
	return found;
}

static gboolean taskto_load(gpointer address) {
	GtkWindow *window = taskto_shown();
	if (window) webkit_web_view_load_uri(WEBKIT_WEB_VIEW(gtk_bin_get_child(GTK_BIN(window))), address);
	return G_SOURCE_REMOVE;
}

static gboolean taskto_run(gpointer script) {
	GtkWindow *window = taskto_shown();
	if (window) webkit_web_view_evaluate_javascript(WEBKIT_WEB_VIEW(gtk_bin_get_child(GTK_BIN(window))), script, -1, "taskto-app", NULL, NULL, NULL, NULL);
	return G_SOURCE_REMOVE;
}

static void taskto_sign_in(GtkButton *button, gpointer data) { tasktoSignIn(); }

static gboolean taskto_offer(gpointer label) {
	GtkWindow *window = taskto_shown();
	GtkWidget *bar = window ? gtk_window_get_titlebar(window) : NULL;
	if (!GTK_IS_HEADER_BAR(bar)) return G_SOURCE_REMOVE;
	GtkWidget *button = gtk_button_new_with_label(label);
	gtk_widget_set_focus_on_click(button, FALSE);
	g_signal_connect(button, "clicked", G_CALLBACK(taskto_sign_in), NULL);
	gtk_header_bar_pack_end(GTK_HEADER_BAR(bar), button);
	gtk_widget_show(button);
	return G_SOURCE_REMOVE;
}

static void taskto_later(GSourceFunc act, const char *text) {
	g_idle_add_full(G_PRIORITY_DEFAULT_IDLE, act, g_strdup(text), g_free);
}

static void taskto_later_load(const char *text) { taskto_later(taskto_load, text); }

static void taskto_later_offer(const char *text) { taskto_later(taskto_offer, text); }

static void taskto_later_run(const char *text) { taskto_later(taskto_run, text); }
*/
import "C"

import "unsafe"

//export tasktoSignIn
func tasktoSignIn() { frame.signIn() }

//export tasktoLoaded
func tasktoLoaded() { frame.loaded() }

func openInWindow(address string) {
	given := C.CString(address)
	defer C.free(unsafe.Pointer(given))
	C.taskto_later_load(given)
}

func offerSignIn() {
	given := C.CString(systemWords().say("sign_in"))
	defer C.free(unsafe.Pointer(given))
	C.taskto_later_offer(given)
}

func runInWindow(script string) {
	given := C.CString(script)
	defer C.free(unsafe.Pointer(given))
	C.taskto_later_run(given)
}
