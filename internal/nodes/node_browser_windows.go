package nodes

import (
	"net/http"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/privcheck"
)

func NewWindowsBrowserAPI(pin cliowner.Account, state, chrome string, sites []string, next http.Handler) (http.Handler, func(), error) {
	return newWindowsBrowserAPI(pin, state, chrome, sites, next, func() error { return privcheck.CheckNode(windows.GetCurrentProcessToken()) })
}

func newWindowsBrowserAPI(pin cliowner.Account, state, chrome string, sites []string, next http.Handler, allowed func() error, opts ...browser.NodeOption) (http.Handler, func(), error) {
	if next == nil {
		return nil, nil, errNodeLinkClosed
	}
	home, err := homeForSites(pin, sites)
	if err != nil {
		return nil, nil, err
	}
	browsers, stop, err := browser.NewWindowsNodeHandlerChecked(pin, state, chrome, allowed, opts...)
	if err != nil {
		return nil, nil, err
	}
	handler, closeAPI := nodeBrowserAPI(pin, home, browsers, next, stop)
	return handler, closeAPI, nil
}
