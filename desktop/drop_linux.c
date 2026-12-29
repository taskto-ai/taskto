//go:build linux && gtk3

#include <webkit2/webkit2.h>
#include "_cgo_export.h"
#include "drop_linux.h"

#define OWN_WORLD "taskto-app"

static struct {
	WebKitWebView *view;
	char *script;
	GdkDragContext *drag;
	GPtrArray *paths;
	gboolean waiting, dropping, asking, moved, accepts, giving;
	int x, y;
	guint leave, turn;
	char **granted;
} drop;

typedef struct {
	char *tree;
	char **files;
	int pasted, x, y;
} Handover;

static GQueue handovers = G_QUEUE_INIT;

static gboolean brings_files(GdkDragContext *context) {
	GList *targets = gdk_drag_context_list_targets(context);
	return !gtk_drag_get_source_widget(context) &&
		g_list_find(targets, gdk_atom_intern_static_string("text/uri-list")) &&
		!g_list_find(targets, gdk_atom_intern_static_string("org.webkitgtk.WebKit.custom-pasteboard-data"));
}

static void run_script(const char *step, int x, int y, const char *tree, GAsyncReadyCallback done, gpointer data) {
	GVariantBuilder given;
	g_variant_builder_init(&given, G_VARIANT_TYPE_VARDICT);
	g_variant_builder_add(&given, "{sv}", "step", g_variant_new_string(step));
	g_variant_builder_add(&given, "{sv}", "x", g_variant_new_double(x));
	g_variant_builder_add(&given, "{sv}", "y", g_variant_new_double(y));
	g_variant_builder_add(&given, "{sv}", "tree", g_variant_new_string(tree));
	webkit_web_view_call_async_javascript_function(drop.view, drop.script, -1, g_variant_builder_end(&given), OWN_WORLD, NULL, NULL, done, data);
}

static gboolean script_agreed(GObject *view, GAsyncResult *result) {
	JSCValue *value = webkit_web_view_call_async_javascript_function_finish(WEBKIT_WEB_VIEW(view), result, NULL);
	gboolean yes = value && jsc_value_to_boolean(value);
	g_clear_object(&value);
	return yes;
}

static void forget_drag(void) {
	if (drop.leave) g_source_remove(drop.leave);
	g_clear_object(&drop.drag);
	g_clear_pointer(&drop.paths, g_ptr_array_unref);
	drop.leave = 0;
	drop.waiting = drop.dropping = drop.asking = drop.moved = drop.accepts = FALSE;
	drop.turn++;
}

static void show_answer(guint32 time) {
	GdkDragAction action = gdk_drag_context_get_actions(drop.drag) & GDK_ACTION_COPY ? GDK_ACTION_COPY : gdk_drag_context_get_suggested_action(drop.drag);
	gdk_drag_status(drop.drag, drop.accepts ? action : 0, time);
}

static void ask_page(void);

static void page_answered(GObject *view, GAsyncResult *result, gpointer turn) {
	gboolean accepts = script_agreed(view, result);
	if (GPOINTER_TO_UINT(turn) != drop.turn || !drop.drag) return;
	drop.asking = FALSE;
	drop.accepts = accepts;
	show_answer(GDK_CURRENT_TIME);
	if (drop.moved) ask_page();
}

static void ask_page(void) {
	drop.moved = drop.asking;
	if (drop.asking) return;
	drop.asking = TRUE;
	run_script("over", drop.x, drop.y, "", page_answered, GUINT_TO_POINTER(drop.turn));
}

static gboolean left(gpointer data) {
	drop.leave = 0;
	if (drop.paths) run_script("leave", 0, 0, "", NULL, NULL);
	forget_drag();
	return G_SOURCE_REMOVE;
}

static gboolean on_motion(GtkWidget *view, GdkDragContext *context, int x, int y, guint time, gpointer data) {
	if (drop.leave) {
		g_source_remove(drop.leave);
		left(NULL);
	}
	if (drop.drag != context) {
		if (!brings_files(context)) return FALSE;
		forget_drag();
		drop.drag = g_object_ref(context);
		drop.waiting = TRUE;
		gtk_drag_get_data(view, context, gdk_atom_intern_static_string("text/uri-list"), time);
	}
	if (!drop.waiting && !drop.paths) return FALSE;
	drop.x = x;
	drop.y = y;
	show_answer(time);
	if (drop.paths) ask_page();
	return TRUE;
}

static void on_leave(GtkWidget *view, GdkDragContext *context, guint time, gpointer data) {
	if (drop.drag == context && !drop.leave && !drop.dropping) drop.leave = g_idle_add(left, NULL);
}

static void take_drop(guint32 time) {
	GPtrArray *paths = g_steal_pointer(&drop.paths);
	gtk_drag_finish(drop.drag, paths != NULL, FALSE, time);
	if (paths) {
		tasktoDropped((char **)paths->pdata, paths->len, drop.x, drop.y);
		g_ptr_array_unref(paths);
	}
	forget_drag();
}

static gboolean on_drop(GtkWidget *view, GdkDragContext *context, int x, int y, guint time, gpointer data) {
	if (drop.drag != context || (!drop.waiting && !drop.paths)) return FALSE;
	if (drop.leave) g_source_remove(drop.leave);
	drop.leave = 0;
	drop.x = x;
	drop.y = y;
	if (drop.waiting) drop.dropping = TRUE;
	else take_drop(time);
	return TRUE;
}

GPtrArray *taskto_local_paths(char **uris) {
	GPtrArray *paths = g_ptr_array_new_with_free_func(g_free);
	for (char **uri = uris; paths && uri && *uri; uri++) {
		char *host = NULL, *path = g_filename_from_uri(*uri, &host, NULL);
		if (path && (!host || !g_ascii_strcasecmp(host, "localhost") || !g_ascii_strcasecmp(host, g_get_host_name()))) g_ptr_array_add(paths, path);
		else {
			g_free(path);
			g_clear_pointer(&paths, g_ptr_array_unref);
		}
		g_free(host);
	}
	g_strfreev(uris);
	if (paths && !paths->len) g_clear_pointer(&paths, g_ptr_array_unref);
	return paths;
}

static void on_data(GtkWidget *view, GdkDragContext *context, int x, int y, GtkSelectionData *selection, guint info, guint time, gpointer data) {
	if (drop.drag != context || !drop.waiting) return;
	g_signal_stop_emission_by_name(view, "drag-data-received");
	drop.waiting = FALSE;
	drop.paths = taskto_local_paths(gtk_selection_data_get_uris(selection));
	if (drop.dropping) take_drop(time);
	else if (drop.paths) ask_page();
}

static gboolean on_chooser(WebKitWebView *view, WebKitFileChooserRequest *request, gpointer data) {
	if (!drop.granted || !webkit_file_chooser_request_get_select_multiple(request)) return FALSE;
	webkit_file_chooser_request_select_files(request, (const char *const *)drop.granted);
	g_clear_pointer(&drop.granted, g_strfreev);
	return TRUE;
}

static void forget_handover(gpointer data) {
	Handover *over = data;
	g_strfreev(over->files);
	g_free(over->tree);
	g_free(over);
}

static void give_next(void);

static void page_done(GObject *view, GAsyncResult *result, gpointer data) {
	Handover *over = data;
	gboolean took = script_agreed(view, result);
	g_clear_pointer(&drop.granted, g_strfreev);
	if (!took && over->pasted && drop.view) webkit_web_view_execute_editing_command(drop.view, WEBKIT_EDITING_COMMAND_PASTE);
	forget_handover(over);
	drop.giving = FALSE;
	give_next();
}

static void give(Handover *over) {
	drop.granted = g_steal_pointer(&over->files);
	run_script(over->pasted ? "paste" : "drop", over->x, over->y, over->tree, page_done, over);
}

static void page_asked(GObject *view, GAsyncResult *result, gpointer data) {
	gboolean takes = script_agreed(view, result);
	if (takes && drop.view) {
		give(data);
		return;
	}
	if (drop.view) run_script("leave", 0, 0, "", NULL, NULL);
	forget_handover(data);
	drop.giving = FALSE;
	give_next();
}

static void give_next(void) {
	Handover *over = drop.giving || !drop.view ? NULL : g_queue_pop_head(&handovers);
	if (!over) return;
	drop.giving = TRUE;
	if (over->pasted) give(over);
	else run_script("over", over->x, over->y, "", page_asked, over);
}

static gboolean hand_over(gpointer data) {
	if (drop.view) g_queue_push_tail(&handovers, data);
	else forget_handover(data);
	give_next();
	return G_SOURCE_REMOVE;
}

void taskto_hand_over(int pasted, const char *tree, const char *files, size_t size, int x, int y) {
	Handover *over = g_new0(Handover, 1);
	GPtrArray *list = g_ptr_array_new();
	for (const char *file = files; file < files + size; file += strlen(file) + 1) g_ptr_array_add(list, g_strdup(file));
	if (list->len) {
		g_ptr_array_add(list, NULL);
		over->files = (char **)g_ptr_array_free(list, FALSE);
	} else g_ptr_array_free(list, TRUE);
	over->tree = g_strdup(tree);
	over->pasted = pasted;
	over->x = x;
	over->y = y;
	g_idle_add(hand_over, over);
}

static void on_destroy(GtkWidget *view, gpointer data) {
	forget_drag();
	g_queue_clear_full(&handovers, forget_handover);
	drop.view = NULL;
}

static void in_every_page(WebKitWebView *view, WebKitUserScript *script) {
	webkit_user_content_manager_add_script(webkit_web_view_get_user_content_manager(view), script);
	webkit_user_script_unref(script);
}

static void prepare_pages(WebKitWebView *view, const char *source) {
	const WebKitUserContentInjectedFrames where = WEBKIT_USER_CONTENT_INJECT_TOP_FRAME;
	const WebKitUserScriptInjectionTime when = WEBKIT_USER_SCRIPT_INJECT_AT_DOCUMENT_START;
	in_every_page(view, webkit_user_script_new(source, where, when, NULL, NULL));
	in_every_page(view, webkit_user_script_new_for_world("globalThis.takes = false", where, when, OWN_WORLD, NULL, NULL));
}

void taskto_take_drops(WebKitWebView *view, const char *script, const char *page_script) {
	drop.view = view;
	drop.script = g_strdup(script);
	prepare_pages(view, page_script);
	g_signal_connect(view, "drag-motion", G_CALLBACK(on_motion), NULL);
	g_signal_connect(view, "drag-leave", G_CALLBACK(on_leave), NULL);
	g_signal_connect(view, "drag-drop", G_CALLBACK(on_drop), NULL);
	g_signal_connect(view, "drag-data-received", G_CALLBACK(on_data), NULL);
	g_signal_connect(view, "run-file-chooser", G_CALLBACK(on_chooser), NULL);
	g_signal_connect(view, "destroy", G_CALLBACK(on_destroy), NULL);
}
