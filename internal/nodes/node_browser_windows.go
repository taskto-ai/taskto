package nodes

import (
	"net/http"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
)

func NewWindowsBrowserAPI(pin cliowner.Account, state, chrome string, sites []string, next http.Handler) (http.Handler, func(), error) {
	if next == nil {
		return nil, nil, errNodeLinkClosed
	}
	home, err := homeForSites(pin, sites)
	if err != nil {
		return nil, nil, err
	}
	browsers, stop, err := browser.NewWindowsNodeHandler(pin, state, chrome)
	if err != nil {
		return nil, nil, err
	}
	handler, closeAPI := nodeBrowserAPI(pin, home, browsers, next, stop)
	return handler, closeAPI, nil
}
