// Command beagle is Beagle CRM from the terminal.
package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	// After the first Ctrl-C the default handling comes back, so a second one
	// ends a process stuck in something that cannot be cancelled (a keychain
	// prompt, a read from the terminal).
	context.AfterFunc(ctx, stop)
	code := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
