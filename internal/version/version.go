// Package version holds the build's version and the user agent built from it.
package version

import "runtime"

// Version is set at release time with -ldflags "-X ...version.Version=1.2.3".
var Version = "dev"

// UserAgent identifies this client to the API.
func UserAgent() string {
	return "beagle-cli/" + Version + " (" + runtime.GOOS + " " + runtime.GOARCH + ")"
}
