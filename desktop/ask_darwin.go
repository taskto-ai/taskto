//go:build darwin && cgo

package main

/*
#include <stdlib.h>
int tasktoAsk(const char *title, const char *text, const char *yes, const char *no);
int tasktoPersonQuits(void);
char *tasktoLanguages(void);
*/
import "C"

import (
	"strings"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func askPerson(title, text, yes, no string) bool {
	return application.InvokeSyncWithResult(func() bool {
		given := []*C.char{C.CString(title), C.CString(text), C.CString(yes), C.CString(no)}
		agreed := C.tasktoAsk(given[0], given[1], given[2], given[3])
		for _, one := range given {
			C.free(unsafe.Pointer(one))
		}
		return agreed != 0
	})
}

func personQuits() bool { return C.tasktoPersonQuits() != 0 }

func systemLanguages() []string {
	listed := C.tasktoLanguages()
	defer C.free(unsafe.Pointer(listed))
	return strings.Split(C.GoString(listed), ",")
}
