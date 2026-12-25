package main

import "github.com/wailsapp/go-webview2/webviewloader"

const webviewMissing = "taskto needs Microsoft's WebView2 Runtime to show its windows, and this computer doesn't have it. Install it from https://developer.microsoft.com/microsoft-edge/webview2/ and open taskto again."

func webviewProblem() string {
	return explainWebview(webviewloader.GetAvailableCoreWebView2BrowserVersionString(""))
}

func explainWebview(found string, err error) string {
	if err != nil || found == "" {
		return webviewMissing
	}
	return ""
}
