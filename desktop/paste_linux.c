//go:build linux && gtk3

#include <webkit2/webkit2.h>
#include "_cgo_export.h"
#include "drop_linux.h"

static const char *const file_managers[] = {"x-special/gnome-copied-files", "x-special/mate-copied-files", "application/x-kde4-urilist"};

static GdkAtom copied = GDK_NONE;

static GtkClipboard *clipboard(void) { return gtk_clipboard_get(GDK_SELECTION_CLIPBOARD); }

static void targets_told(GtkClipboard *from, GdkAtom *targets, int count, gpointer data) {
	copied = GDK_NONE;
	for (guint i = 0; i < G_N_ELEMENTS(file_managers) && copied == GDK_NONE; i++) {
		GdkAtom wanted = gdk_atom_intern_static_string(file_managers[i]);
		for (int at = 0; targets && at < count; at++)
			if (targets[at] == wanted) copied = wanted;
	}
}

static void on_change(GtkClipboard *from, GdkEvent *event, gpointer data) {
	copied = GDK_NONE;
	gtk_clipboard_request_targets(from, targets_told, NULL);
}

static gboolean pastes(const GdkEventKey *event) {
	GdkModifierType held = event->state & gtk_accelerator_get_default_mod_mask();
	guint key = event->keyval;
	if (held == GDK_SHIFT_MASK) return key == GDK_KEY_Insert || key == GDK_KEY_KP_Insert;
	if (held != GDK_CONTROL_MASK) return !held && key == GDK_KEY_Paste;
	if (key > 0x7f) gdk_keymap_translate_keyboard_state(gdk_keymap_get_for_display(gdk_window_get_display(event->window)), event->hardware_keycode, 0, 0, &key, NULL, NULL, NULL);
	return key == GDK_KEY_v || key == GDK_KEY_V;
}

static char **addresses(GtkSelectionData *selection) {
	const guchar *given = gtk_selection_data_get_data(selection);
	int size = gtk_selection_data_get_length(selection);
	if (!given || size <= 0) return NULL;
	char *text = g_strndup((const char *)given, size);
	char **lines = g_strsplit_set(text, "\r\n", -1);
	GPtrArray *found = g_ptr_array_new();
	for (char **line = lines; *line; line++)
		if (**line && !(line == lines && (g_str_equal(*line, "copy") || g_str_equal(*line, "cut")))) g_ptr_array_add(found, g_strdup(*line));
	g_ptr_array_add(found, NULL);
	g_strfreev(lines);
	g_free(text);
	return (char **)g_ptr_array_free(found, FALSE);
}

static void brought(GtkClipboard *from, GtkSelectionData *selection, gpointer held) {
	WebKitWebView *view = held;
	GPtrArray *paths = taskto_local_paths(addresses(selection));
	if (paths) {
		tasktoPasted((char **)paths->pdata, paths->len);
		g_ptr_array_unref(paths);
	} else webkit_web_view_execute_editing_command(view, WEBKIT_EDITING_COMMAND_PASTE);
	g_object_unref(view);
}

static gboolean on_key(GtkWidget *view, GdkEventKey *event, gpointer data) {
	if (copied == GDK_NONE || !pastes(event)) return FALSE;
	gtk_clipboard_request_contents(clipboard(), copied, brought, g_object_ref(view));
	return TRUE;
}

static void on_destroy(GtkWidget *view, gpointer data) { g_signal_handlers_disconnect_by_data(clipboard(), view); }

void taskto_take_pastes(WebKitWebView *view) {
	g_signal_connect(clipboard(), "owner-change", G_CALLBACK(on_change), view);
	g_signal_connect(view, "key-press-event", G_CALLBACK(on_key), NULL);
	g_signal_connect(view, "destroy", G_CALLBACK(on_destroy), NULL);
	on_change(clipboard(), NULL, NULL);
}
