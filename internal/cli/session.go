package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/BeagleSoftwareUK/beagle-cli/internal/api"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/auth"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/config"
	"github.com/BeagleSoftwareUK/beagle-cli/internal/version"
)

func (a *App) loginCmd() *cobra.Command {
	var noBrowser, insecure bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Sign this terminal in through your browser",
		Long: "Opens Beagle CRM in your browser to approve this terminal. The session is kept in\n" +
			"your operating system's keychain and can be revoked under Settings, Signed-in apps.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.login(cmd.Context(), noBrowser, insecure)
		},
	}
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "print the address instead of opening a browser")
	cmd.Flags().BoolVar(&insecure, "insecure-storage", false,
		"keep the session in a plain file (for machines with no keychain)")
	return cmd
}

func (a *App) login(ctx context.Context, noBrowser, insecure bool) error {
	host, err := a.Host()
	if err != nil {
		return err
	}
	cfg, err := a.config()
	if err != nil {
		return err
	}

	// The keychain is the default every time; the file is used only for the
	// sign-in that asks for it.
	cfg.Host = host
	cfg.CredentialStorage = config.StorageKeyring
	if insecure {
		cfg.CredentialStorage = config.StorageFile
	}
	store, err := a.NewStore(cfg)
	if err != nil {
		return err
	}
	// Find out that there is no keychain before sending anyone to a browser.
	if _, err := store.Load(host); err != nil {
		return err
	}

	anonymous := api.New(host, nil)
	opts := auth.LoginOptions{Host: host, DeviceName: auth.DeviceName(), Out: a.Err}
	if !noBrowser {
		opts.OpenBrowser = a.OpenBrowser
	}
	creds, err := auth.Login(ctx, anonymous, opts)
	if err != nil {
		return err
	}

	if err := store.Save(host, creds); err != nil {
		return err
	}
	if err := config.Save(cfg); err != nil {
		return err
	}
	auth.ForgetElsewhere(cfg, host)
	a.cfg, a.store, a.client, a.manager = cfg, store, nil, nil

	client, err := a.API()
	if err != nil {
		return err
	}
	me, err := client.Me(ctx)
	if err != nil {
		return err
	}
	if insecure {
		fmt.Fprintf(a.Err, "The session is stored unencrypted in %s.\n", store.Describe())
	}
	return a.printer().Result(me, func() { a.printer().Line("Signed in as %s.", describe(me)) })
}

func describe(me api.Me) string {
	who := me.Beagle.Name
	if who == "" {
		who = me.Beagle.Email
	}
	if me.Organisation != nil {
		who += " in " + me.Organisation.Name
	}
	return who
}

func (a *App) logoutCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Sign this terminal out",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			host, err := a.Host()
			if err != nil {
				return err
			}
			store, err := a.credentialStore()
			if err != nil {
				return err
			}
			client, err := a.API()
			if err != nil {
				return err
			}
			// Tell the server first, so the session dies there too. If it
			// cannot be told, the local copy still goes.
			serverErr := client.Logout(cmd.Context())
			if err := store.Delete(host); err != nil {
				return err
			}
			if cfg, err := a.config(); err == nil {
				auth.ForgetElsewhere(cfg, host)
			}
			signedOut := errors.Is(serverErr, api.ErrSignedOut) || errors.Is(serverErr, api.ErrSessionEnded)
			if serverErr != nil && !signedOut {
				fmt.Fprintf(a.Err, "Signed out here, but the server could not be told (%v).\n"+
					"Revoke this terminal under Settings, Signed-in apps.\n", serverErr)
			}
			return a.printer().Result(map[string]string{"status": "signed_out"}, func() {
				a.printer().Line("Signed out.")
			})
		},
	}
}

func (a *App) whoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show who is signed in, and where",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.API()
			if err != nil {
				return err
			}
			me, err := client.Me(cmd.Context())
			if err != nil {
				return err
			}
			host, _ := a.Host()
			return a.printer().Result(me, func() {
				org, role := "", ""
				if me.Organisation != nil {
					org = me.Organisation.Name
				}
				if me.Role != nil {
					role = *me.Role
				}
				a.printer().Fields("Name", me.Beagle.Name, "Email", me.Beagle.Email,
					"Organisation", org, "Role", role, "Server", host)
			})
		},
	}
}

func (a *App) orgCmd() *cobra.Command {
	cmd := group("org", "List or switch organisation")

	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List the organisations you belong to",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := a.API()
			if err != nil {
				return err
			}
			me, err := client.Me(cmd.Context())
			if err != nil {
				return err
			}
			return a.printer().Result(me.Organisations, func() {
				rows := make([][]string, 0, len(me.Organisations))
				for _, o := range me.Organisations {
					current := ""
					if me.Organisation != nil && me.Organisation.ID == o.ID {
						current = "*"
					}
					rows = append(rows, []string{current, o.Name, o.Slug})
				}
				a.printer().Table([]string{"", "NAME", "SLUG"}, rows)
			})
		},
	})

	cmd.AddCommand(&cobra.Command{
		Use:   "switch <name or slug>",
		Short: "Move this terminal's session to another organisation",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			client, err := a.API()
			if err != nil {
				return err
			}
			me, err := client.Me(ctx)
			if err != nil {
				return err
			}
			target, err := pickOrganisation(me.Organisations, args[0])
			if err != nil {
				return err
			}
			host, err := a.Host()
			if err != nil {
				return err
			}
			err = a.manager.Switch(ctx, func(ctx context.Context, token string) (api.Tokens, error) {
				return api.New(host, fixedToken(token)).SwitchOrganisation(ctx, target.ID)
			})
			if err != nil {
				return err
			}
			return a.printer().Result(target, func() { a.printer().Line("Now in %s.", target.Name) })
		},
	})
	return cmd
}

// fixedToken is a token source for one call made while the manager is locked.
// It cannot refresh: a 401 is reported as it is.
type fixedToken string

func (t fixedToken) Token(context.Context) (string, error) { return string(t), nil }
func (t fixedToken) Refresh(context.Context, string) (string, error) {
	return "", api.ErrSessionEnded
}

func pickOrganisation(all []api.Organisation, want string) (api.Organisation, error) {
	var matches []api.Organisation
	for _, o := range all {
		if o.ID == want || strings.EqualFold(o.Slug, want) || strings.EqualFold(o.Name, want) {
			return o, nil
		}
		if strings.Contains(strings.ToLower(o.Name), strings.ToLower(want)) {
			matches = append(matches, o)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return api.Organisation{}, usagef("you do not belong to an organisation called %q; see `beagle org list`", want)
	default:
		return api.Organisation{}, usagef("%q matches more than one organisation; use the slug from `beagle org list`", want)
	}
}

func (a *App) setupCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "setup",
		Short: "Guided first run: choose the server, sign in, check everything works",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if a.jsonFlag {
				return usagef("`beagle setup` asks questions; use `beagle login` in a script")
			}
			current, err := a.Host()
			if err != nil {
				return err
			}
			fmt.Fprintf(a.Err, "Beagle CRM address [%s]: ", current)
			answer, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
			if answer = strings.TrimSpace(answer); answer != "" {
				host, err := config.NormaliseHost(answer)
				if err != nil {
					return usagef("%v", err)
				}
				a.host = host
			}
			if err := a.login(cmd.Context(), false, false); err != nil {
				return err
			}
			fmt.Fprintln(a.Out)
			return a.doctor(cmd.Context())
		},
	}
}

func (a *App) doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check the connection, the sign-in and this version",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return a.doctor(cmd.Context()) },
	}
}

type check struct {
	Name   string `json:"check"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// errChecksFailed makes `beagle doctor` exit non-zero without printing more.
var errChecksFailed = errors.New("some checks failed")

func (a *App) doctor(ctx context.Context) error {
	var checks []check
	add := func(name string, ok bool, detail string) { checks = append(checks, check{name, ok, detail}) }

	host, err := a.Host()
	if err != nil {
		add("Server address", false, err.Error())
	} else {
		add("Server address", true, host)
	}

	if host != "" {
		meta, err := api.New(host, nil).Meta(ctx)
		if err != nil {
			add("Server reachable", false, err.Error())
		} else {
			add("Server reachable", true, "API "+meta.APIVersion)
			min := ""
			if meta.MinSupportedCLIVersion != nil {
				min = *meta.MinSupportedCLIVersion
			}
			switch {
			case min == "" || version.Version == "dev":
				add("Version", true, version.Version)
			case olderThan(version.Version, min):
				add("Version", false, fmt.Sprintf("%s is older than the server accepts (%s); upgrade beagle", version.Version, min))
			default:
				add("Version", true, version.Version)
			}
		}
	}

	if dir, err := config.Dir(); err == nil {
		if _, statErr := os.Stat(dir); statErr == nil {
			add("Configuration", true, dir)
		} else {
			add("Configuration", true, dir+" (not created yet)")
		}
	}

	store, err := a.credentialStore()
	switch {
	case err != nil:
		add("Session storage", false, err.Error())
	case host != "":
		creds, loadErr := store.Load(host)
		_, plain := store.(*auth.FileStore)
		switch {
		case loadErr != nil:
			add("Session storage", false, loadErr.Error())
		case creds == nil:
			add("Signed in", false, "no; run `beagle login`")
		case plain:
			add("Session storage", false, "unencrypted, in "+store.Describe()+"; sign in again without --insecure-storage to use the keychain")
		default:
			add("Session storage", true, store.Describe())
		}
		if loadErr == nil && creds != nil {
			if client, err := a.API(); err == nil {
				if me, err := client.Me(ctx); err != nil {
					_, message, _ := classify(err)
					add("Signed in", false, message)
				} else {
					add("Signed in", true, describe(me))
				}
			}
		}
	}

	failed := false
	for _, c := range checks {
		failed = failed || !c.OK
	}
	if err := a.printer().Result(checks, func() {
		for _, c := range checks {
			mark := "ok  "
			if !c.OK {
				mark = "FAIL"
			}
			a.printer().Line("%s  %-16s %s", mark, c.Name, c.Detail)
		}
	}); err != nil {
		return err
	}
	if failed {
		return errChecksFailed
	}
	return nil
}

// olderThan compares dotted versions number by number. A part that is not a
// number counts as zero. With the numbers equal, a pre-release ("1.3.0-rc.1")
// is older than the release it leads to ("1.3.0").
func olderThan(have, want string) bool {
	haveNums, havePre := splitVersion(have)
	wantNums, wantPre := splitVersion(want)
	for i := 0; i < len(haveNums) || i < len(wantNums); i++ {
		var a, b int
		if i < len(haveNums) {
			a, _ = strconv.Atoi(leadingDigits(haveNums[i]))
		}
		if i < len(wantNums) {
			b, _ = strconv.Atoi(leadingDigits(wantNums[i]))
		}
		if a != b {
			return a < b
		}
	}
	return havePre && !wantPre
}

func splitVersion(v string) (numbers []string, prerelease bool) {
	v, _, prerelease = strings.Cut(strings.TrimPrefix(v, "v"), "-")
	return strings.Split(v, "."), prerelease
}

func leadingDigits(s string) string {
	for i, r := range s {
		if r < '0' || r > '9' {
			return s[:i]
		}
	}
	return s
}

func (a *App) tuiCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Browse and update Beagle CRM full screen",
		Long: "A full-screen view of your tasks, customers and projects. Press ? inside it for the keys.\n" +
			"It needs a terminal: in a script or a pipe, use the other commands.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if a.jsonFlag {
				return usagef("--json does not apply to the full-screen view")
			}
			if !a.IsTerminal() {
				return usagef("`beagle tui` needs a terminal; in a script or a pipe, use the other commands")
			}
			client, err := a.API()
			if err != nil {
				return err
			}
			host, err := a.Host()
			if err != nil {
				return err
			}
			// Asked before the screen is taken over, so that not being signed
			// in is reported the usual way.
			me, err := client.Me(cmd.Context())
			if err != nil {
				return err
			}
			return a.RunTUI(cmd.Context(), client, host, me)
		},
	}
}
