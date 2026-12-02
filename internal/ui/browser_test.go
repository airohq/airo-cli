package ui

import "testing"

func TestWebPage(t *testing.T) {
	for address, want := range map[string]bool{
		"https://connect.example.com/connections/acme-slack/install": true,
		"http://127.0.0.1:8250/callback":                             true,
		"http://localhost:8250/callback":                             true,
		"http://[::1]:8250/callback":                                 true,
		"http://connect.example.com/install":                         false,
		"file:///Applications/Calculator.app":                        false,
		"-a Calculator":                                              false,
		"vscode://file/etc/passwd":                                   false,
		"https://user:secret@example.com/":                           false,
		"https:///no-host":                                           false,
		"":                                                           false,
	} {
		if got := WebPage(address); got != want {
			t.Errorf("WebPage(%q) = %t, want %t", address, got, want)
		}
	}
}
