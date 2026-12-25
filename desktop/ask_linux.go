//go:build linux && gtk3

package main

/*
#cgo pkg-config: gtk+-3.0
#include <stdlib.h>
#include <gtk/gtk.h>

extern void tasktoAnswered(int agreed);

static void taskto_answer(GtkDialog *dialog, gint response, gpointer data) {
	gtk_widget_destroy(GTK_WIDGET(dialog));
	tasktoAnswered(response == GTK_RESPONSE_ACCEPT);
}

static void taskto_question(const char *title, const char *text, const char *yes, const char *no) {
	GtkWidget *dialog = gtk_message_dialog_new(NULL, 0, GTK_MESSAGE_QUESTION, GTK_BUTTONS_NONE, "%s", title);
	gtk_message_dialog_format_secondary_text(GTK_MESSAGE_DIALOG(dialog), "%s", text);
	gtk_window_set_title(GTK_WINDOW(dialog), "taskto");
	gtk_dialog_add_button(GTK_DIALOG(dialog), no, GTK_RESPONSE_CANCEL);
	gtk_dialog_add_button(GTK_DIALOG(dialog), yes, GTK_RESPONSE_ACCEPT);
	gtk_dialog_set_default_response(GTK_DIALOG(dialog), GTK_RESPONSE_CANCEL);
	gtk_window_set_position(GTK_WINDOW(dialog), GTK_WIN_POS_CENTER);
	gtk_window_set_keep_above(GTK_WINDOW(dialog), TRUE);
	g_signal_connect(dialog, "response", G_CALLBACK(taskto_answer), NULL);
	gtk_window_present(GTK_WINDOW(dialog));
}
*/
import "C"

import (
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

var answered = make(chan bool, 1)

//export tasktoAnswered
func tasktoAnswered(agreed C.int) { answered <- agreed != 0 }

func askPerson(title, text, yes, no string) bool {
	application.InvokeAsync(func() {
		given := []*C.char{C.CString(title), C.CString(text), C.CString(yes), C.CString(no)}
		C.taskto_question(given[0], given[1], given[2], given[3])
		for _, one := range given {
			C.free(unsafe.Pointer(one))
		}
	})
	return <-answered
}
