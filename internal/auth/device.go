package auth

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// DeviceName is the label this terminal shows under Settings, Signed-in apps.
// It is kept to letters, digits, dots and hyphens: the approval address is
// carried through the log-in redirect, which other characters do not survive.
func DeviceName() string {
	name := ""
	if runtime.GOOS == "darwin" {
		// The name set in System Settings ("Steven's MacBook Pro") tells
		// machines apart better than the network hostname does.
		if out, err := exec.Command("scutil", "--get", "ComputerName").Output(); err == nil {
			name = strings.TrimSpace(string(out))
		}
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	return SanitiseDeviceName(name)
}

// SanitiseDeviceName reduces a name to the characters the server keeps.
func SanitiseDeviceName(name string) string {
	var b strings.Builder
	lastHyphen := true
	for _, r := range strings.TrimSuffix(name, ".local") {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.':
			b.WriteRune(r)
			lastHyphen = false
		case !lastHyphen:
			b.WriteByte('-')
			lastHyphen = true
		}
	}
	out := strings.Trim(b.String(), "-.")
	if len(out) > 60 {
		out = strings.Trim(out[:60], "-.")
	}
	if out == "" {
		return "terminal"
	}
	return out
}

// OpenBrowser opens url in the default browser.
func OpenBrowser(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	default:
		return exec.Command("xdg-open", url).Start()
	}
}
