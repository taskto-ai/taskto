//go:build linux && gtk3

package main

/*
#cgo pkg-config: gtk+-3.0
#include <stdlib.h>
#include <gtk/gtk.h>

static gboolean taskto_expire(gpointer dialog) {
	gtk_dialog_response(GTK_DIALOG(dialog), GTK_RESPONSE_CLOSE);
	return G_SOURCE_REMOVE;
}

static void taskto_tell(const char *text) {
	if (!gtk_init_check(NULL, NULL)) return;
	GtkWidget *dialog = gtk_message_dialog_new(NULL, 0, GTK_MESSAGE_WARNING, GTK_BUTTONS_CLOSE, "%s", text);
	gtk_window_set_title(GTK_WINDOW(dialog), "taskto");
	g_timeout_add_seconds(60, taskto_expire, dialog);
	gtk_dialog_run(GTK_DIALOG(dialog));
}
*/
import "C"

import (
	"fmt"
	"os"
	"unsafe"
)

func tellPerson(text string) {
	fmt.Fprintln(os.Stderr, text)
	_ = os.Setenv("GSETTINGS_BACKEND", "memory")
	message := C.CString(text)
	defer C.free(unsafe.Pointer(message))
	C.taskto_tell(message)
}
