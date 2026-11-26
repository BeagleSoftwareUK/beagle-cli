// Package cli is the beagle command tree.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/api"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/auth"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/config"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/output"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/tui"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/upgrade"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/version"
)

// Exit codes. Scripts can tell "sign in again" from "no such record".
const (
	ExitOK          = 0
	ExitError       = 1
	ExitUsage       = 2
	ExitSignedOut   = 3
	ExitNotFound    = 4
	ExitForbidden   = 5
	ExitRateLimited = 6
	ExitInvalid     = 7
	ExitNetwork     = 8
)

// App carries what every command needs. Fields are filled on first use so
// that `beagle --version` touches neither the keychain nor the network.
type App struct {
	Out io.Writer
	Err io.Writer

	hostFlag string
	jsonFlag bool

	// OpenBrowser and NewStore are replaced in tests.
	OpenBrowser func(string) error
	NewStore    func(config.Config) (auth.Store, error)
	RunTUI      func(ctx context.Context, client *api.Client, host string, me api.Me) error
	IsTerminal  func() bool
	NewUpdater  func() (*upgrade.Updater, error)

	cfg     config.Config
	loaded  bool
	host    string
	store   auth.Store
	manager *auth.Manager
	client  *api.Client
}

func (a *App) printer() output.Printer { return output.Printer{JSON: a.jsonFlag, Out: a.Out} }

func (a *App) config() (config.Config, error) {
	if a.loaded {
		return a.cfg, nil
	}
	cfg, err := config.Load()
	if err != nil {
		return cfg, err
	}
	a.cfg, a.loaded = cfg, true
	return cfg, nil
}

// Host is the server this run talks to.
func (a *App) Host() (string, error) {
	if a.host != "" {
		return a.host, nil
	}
	cfg, err := a.config()
	if err != nil {
		return "", err
	}
	host, err := config.ResolveHost(a.hostFlag, cfg)
	if err != nil {
		return "", err
	}
	a.host = host
	return host, nil
}

func (a *App) credentialStore() (auth.Store, error) {
	if a.store != nil {
		return a.store, nil
	}
	cfg, err := a.config()
	if err != nil {
		return nil, err
	}
	store, err := a.NewStore(cfg)
	if err != nil {
		return nil, err
	}
	a.store = store
	return store, nil
}

// API is the signed-in client.
func (a *App) API() (*api.Client, error) {
	if a.client != nil {
		return a.client, nil
	}
	host, err := a.Host()
	if err != nil {
		return nil, err
	}
	store, err := a.credentialStore()
	if err != nil {
		return nil, err
	}
	manager, err := auth.NewManager(host, store, api.New(host, nil))
	if err != nil {
		return nil, err
	}
	a.manager = manager
	a.client = api.New(host, manager)
	return a.client, nil
}

// NewRoot builds the command tree.
func NewRoot(out, errOut io.Writer) (*cobra.Command, *App) {
	app := &App{Out: out, Err: errOut, OpenBrowser: auth.OpenBrowser, NewStore: auth.NewStore, RunTUI: tui.Run, IsTerminal: tui.HasTerminal, NewUpdater: newUpdater}

	root := &cobra.Command{
		Use:           "beagle",
		Short:         "Beagle CRM from the terminal",
		Version:       version.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	// A mistyped flag is a usage mistake, said so by its type and not by its text.
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err.Error()} })
	root.SetOut(out)
	root.SetErr(errOut)
	root.PersistentFlags().StringVar(&app.hostFlag, "host", "", "Beagle CRM address (default "+config.DefaultHost+", or BEAGLE_HOST)")
	root.PersistentFlags().BoolVar(&app.jsonFlag, "json", false, "print JSON instead of text")

	root.AddCommand(
		app.loginCmd(), app.logoutCmd(), app.whoamiCmd(), app.orgCmd(),
		app.setupCmd(), app.doctorCmd(),
		app.customersCmd(), app.contactsCmd(), app.projectsCmd(), app.tasksCmd(),
		app.notesCmd(), app.timeCmd(), app.searchCmd(), app.tuiCmd(), app.upgradeCmd(),
	)
	return root, app
}

// Run executes the command line and returns the process exit code.
func Run(ctx context.Context, args []string, out, errOut io.Writer) int {
	root, app := NewRoot(out, errOut)
	return app.execute(ctx, root, args)
}

func (a *App) execute(ctx context.Context, root *cobra.Command, args []string) int {
	root.SetArgs(args)
	cmd, err := root.ExecuteContextC(ctx)
	if err == nil {
		return ExitOK
	}
	return a.report(cmd, err)
}

// usageError marks a mistake in how the command was typed.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error { return usageError{fmt.Sprintf(format, args...)} }

// report prints err for a person or a script and picks the exit code.
func (a *App) report(cmd *cobra.Command, err error) int {
	if errors.Is(err, errChecksFailed) {
		return ExitError // `beagle doctor` has already said what failed
	}
	code, message, hint := classify(err)

	if a.jsonFlag {
		body := map[string]any{"message": message, "exit_code": code}
		var apiErr *api.Error
		if errors.As(err, &apiErr) {
			body["status"] = apiErr.Status
			if len(apiErr.Fields) > 0 {
				body["fields"] = apiErr.Fields
			}
		}
		raw, _ := json.MarshalIndent(map[string]any{"error": body}, "", "  ")
		fmt.Fprintln(a.Err, string(raw))
		return code
	}

	fmt.Fprintln(a.Err, "beagle: "+message)
	var apiErr *api.Error
	if errors.As(err, &apiErr) {
		names := make([]string, 0, len(apiErr.Fields))
		for name := range apiErr.Fields {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			fmt.Fprintf(a.Err, "  %s: %s\n", name, strings.Join(apiErr.Fields[name], "; "))
		}
	}
	if hint != "" {
		fmt.Fprintln(a.Err, hint)
	}
	if code == ExitUsage && cmd != nil {
		fmt.Fprintf(a.Err, "See `%s --help`.\n", cmd.CommandPath())
	}
	return code
}

func classify(err error) (code int, message, hint string) {
	var (
		apiErr *api.Error
		netErr *api.NetworkError
		keyErr *auth.KeyringError
		usage  usageError
		text   = err.Error()
	)
	switch {
	case errors.Is(err, api.ErrSignedOut):
		return ExitSignedOut, "you are not signed in", "Run `beagle login`."
	case errors.Is(err, api.ErrSessionEnded):
		return ExitSignedOut, "your session has ended",
			"It was signed out, or your password or two-factor settings changed. Run `beagle login`."
	case errors.Is(err, auth.ErrDenied):
		return ExitError, text, ""
	case errors.As(err, &keyErr):
		return ExitError, text,
			"On a machine with no keychain, `beagle login --insecure-storage` keeps the session in a plain file instead."
	case errors.As(err, &netErr), errors.Is(err, upgrade.ErrUnreachable):
		return ExitNetwork, text, ""
	case errors.Is(err, upgrade.ErrRateLimited):
		return ExitRateLimited, text, ""
	case errors.As(err, &usage):
		return ExitUsage, text, ""
	case errors.As(err, &apiErr):
		switch apiErr.Status {
		case http.StatusUnauthorized:
			return ExitSignedOut, "your session has ended", "Run `beagle login`."
		case http.StatusForbidden:
			return ExitForbidden, "you are not allowed to do that here", ""
		case http.StatusNotFound:
			if strings.HasPrefix(apiErr.Detail, "no ") {
				return ExitNotFound, apiErr.Detail, ""
			}
			return ExitNotFound, "not found", ""
		case http.StatusTooManyRequests:
			return ExitRateLimited, text, ""
		case http.StatusUnprocessableEntity:
			if len(apiErr.Fields) > 0 {
				return ExitInvalid, "the server did not accept that:", ""
			}
			return ExitInvalid, text, ""
		}
		return ExitError, text, ""
	}
	// cobra's own complaints about commands and argument counts. Flag mistakes
	// arrive as usageError (see NewRoot).
	for _, marker := range []string{"unknown command", "arg(s)", "requires at least"} {
		if strings.Contains(text, marker) {
			return ExitUsage, text, ""
		}
	}
	return ExitError, text, ""
}

// group is a command that only holds subcommands. Without the check, cobra
// answers a mistyped subcommand with the help text and exit code 0.
func group(use, short string) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return usagef("unknown command %q for %q", args[0], cmd.CommandPath())
			}
			return cmd.Help()
		},
	}
}
