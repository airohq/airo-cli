package ui

import (
	"net"
	"net/url"
	"os/exec"
	"runtime"
)

// OpenBrowser opens the address in the person's browser. It is a
// convenience: callers print the address too, for a machine without a
// browser, such as one reached over SSH. It opens only a web page, https or
// http on this machine, because the address may come from the cluster, and
// the system's opener would also start an app for a file: or other URL.
func OpenBrowser(address string) {
	if !WebPage(address) {
		return
	}
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	_ = exec.Command(name, address).Start()
}

// WebPage reports whether address is a page OpenBrowser opens: https, or
// http on a loopback address, such as a sign-in's local callback.
func WebPage(address string) bool {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		host := u.Hostname()
		if host == "localhost" {
			return true
		}
		ip := net.ParseIP(host)
		return ip != nil && ip.IsLoopback()
	}
	return false
}
