package cli

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"net/http"

	"github.com/spf13/cobra"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/upgrade"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/version"
)

// newUpdater describes the running binary to the upgrade package.
func newUpdater() (*upgrade.Updater, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	// Through a symlink (~/bin/beagle -> …) the file to replace is the target.
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return &upgrade.Updater{
		HTTP:      &http.Client{Timeout: 5 * time.Minute},
		API:       upgrade.DefaultAPI,
		UserAgent: version.UserAgent(),
		GOOS:      runtime.GOOS,
		GOARCH:    runtime.GOARCH,
		Exe:       exe,
	}, nil
}

func (a *App) upgradeCmd() *cobra.Command {
	var check, rollback bool
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Replace this beagle with the newest published version",
		Long: `Downloads the newest published version, checks it against its published
SHA-256 checksum, and puts it in place of this one. The version it replaces is
kept beside it, and --rollback brings that back.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if check && rollback {
				return usagef("--check and --rollback cannot be used together")
			}
			u, err := a.NewUpdater()
			if err != nil {
				return err
			}
			current := version.Version

			if rollback {
				if err := u.Rollback(); err != nil {
					if errors.Is(err, upgrade.ErrNoBackup) {
						return usagef("%v", err)
					}
					return err
				}
				return a.printer().Result(map[string]any{"rolled_back": true}, func() {
					a.printer().Line("The previous version is back in place. Run `beagle --version` to see which.")
				})
			}

			if err := u.Managed(); err != nil && !check {
				return err
			}
			latest, err := u.Latest(cmd.Context())
			if err != nil {
				return err
			}
			// A development build has no number to compare, so it is always
			// taken to be behind.
			newer := current == "dev" || olderThan(current, latest.Version)
			result := map[string]any{"current": current, "latest": latest.Version, "available": newer, "upgraded": false}

			switch {
			case !newer:
				return a.printer().Result(result, func() {
					a.printer().Line("beagle %s is the newest version.", current)
				})
			case check:
				return a.printer().Result(result, func() {
					a.printer().Line("beagle %s is available (this is %s). Run `beagle upgrade`.", latest.Version, current)
				})
			}

			if err := u.Apply(cmd.Context(), latest); err != nil {
				return err
			}
			result["upgraded"] = true
			return a.printer().Result(result, func() {
				a.printer().Line("Upgraded from %s to %s.", current, latest.Version)
				a.printer().Line("The previous version is kept; `beagle upgrade --rollback` brings it back.")
			})
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "only say whether a newer version exists")
	cmd.Flags().BoolVar(&rollback, "rollback", false, "go back to the version the last upgrade replaced")
	return cmd
}
