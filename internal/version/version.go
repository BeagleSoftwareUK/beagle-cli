// Package version holds the build's version and the user agent built from it.
package version

import (
	"regexp"
	"runtime"
	"runtime/debug"
)

// Version is set at release time with -ldflags "-X ...version.Version=1.2.3".
// A build made with `go install …@v1.2.3` takes its number from the module.
var Version = "dev"

var released = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

func init() {
	if Version != "dev" {
		return
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		Version = fromModule(info.Main.Version)
	}
}

// fromModule turns a module version into ours. Only a plain release counts:
// "(devel)" and a pseudo-version for an untagged commit stay "dev".
func fromModule(v string) string {
	if released.MatchString(v) {
		return v[1:]
	}
	return "dev"
}

// UserAgent identifies this client to the API.
func UserAgent() string {
	return "beagle-cli/" + Version + " (" + runtime.GOOS + " " + runtime.GOARCH + ")"
}
