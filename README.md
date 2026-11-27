# beagle

[Beagle CRM](https://beaglecrm.uk) from the terminal: look up customers and
projects, add tasks and notes, and log time, by hand or from a script.

## Install

**macOS and Linux**

```sh
curl -fsSL https://beaglecrm.uk/install-cli | sh
```

**Windows** (PowerShell)

```powershell
irm https://beaglecrm.uk/install-cli.ps1 | iex
```

Either one downloads the newest build for your machine from this repository's
[releases](https://github.com/BeagleSoftwareUK/beagle-cli/releases), checks it
against the release's SHA-256 checksum, and installs it for your user only: no
`sudo`, no administrator prompt. On macOS and Linux it goes in `~/.local/bin`;
if that folder is not on your `PATH` the script tells you the line to add.

To read a script before running it, open
[install.sh](install.sh) or [install.ps1](install.ps1). You can also download
an archive from the releases page and put `beagle` anywhere on your `PATH`.

**Homebrew** (macOS and Linux)

```sh
brew install BeagleSoftwareUK/tap/beagle
```

**Scoop** (Windows)

```powershell
scoop bucket add beagle https://github.com/BeagleSoftwareUK/scoop-bucket
scoop install beagle
```

Installed either of these ways, upgrade with `brew upgrade --cask beagle` or
`scoop update beagle`; `beagle upgrade` will point you to it.

**With Go** 1.26 or later:

```sh
go install github.com/BeagleSoftwareUK/beagle-cli/cmd/beagle@latest
```

That puts `beagle` in `~/go/bin`. If your shell answers `command not found`,
add that folder to your `PATH` (for zsh, in `~/.zshrc`) and open a new terminal:

```sh
export PATH="$HOME/go/bin:$PATH"
```

### Upgrading

```sh
beagle upgrade            # install the newest version
beagle upgrade --check    # only say whether there is one
beagle upgrade --rollback # go back to the version the last upgrade replaced
```

The download is checked against its published checksum before anything is
replaced, and the version it replaces is kept beside it as `beagle.old`.

### Unsigned builds

The builds are not yet signed by Apple or Microsoft.

- **Windows:** if you download the `.zip` in a browser, SmartScreen may say
  "Windows protected your PC" the first time you run `beagle.exe`. Choose
  **More info**, then **Run anyway**. The install script above avoids the
  browser download.
- **macOS:** a build downloaded in a browser is quarantined and Gatekeeper will
  refuse it. Use the install script, or clear the flag yourself with
  `xattr -d com.apple.quarantine ./beagle`.

## Sign in

```sh
beagle login
```

This opens Beagle CRM in your browser, where you approve the terminal. If you
sign in with an emailed link, open the link in that same browser. On a machine
with no browser, `beagle login --no-browser` prints the address to open
elsewhere.

The session is kept in your operating system's keychain (macOS Keychain,
Windows Credential Manager, or the Secret Service on Linux). On a machine with
no keychain, `beagle login --insecure-storage` keeps it in a file only you can
read; `beagle doctor` will keep reminding you that it is unencrypted. A session
is never read from an environment variable.

A terminal can do what you can do. You can see and revoke it under Settings,
Signed-in apps, and `beagle logout` ends it from this side.

`beagle setup` walks through all of this, and `beagle doctor` checks that it
works.

## Use

```sh
beagle whoami
beagle org list
beagle org switch acme

beagle customers list --search bakery
beagle customers show "Harbour Lane Bakery"
beagle contacts list --search alex

beagle projects list --status active
beagle projects show PR-00012

beagle tasks list --today
beagle tasks list --project PR-00012
beagle tasks add "Order the cable" --due tomorrow --project PR-00012
beagle tasks done TSK-00042
beagle tasks reopen TSK-00042

beagle notes list --customer "Harbour Lane Bakery"
beagle notes add "Rang back, wants a quote by Friday" --customer "Harbour Lane Bakery"
git log -1 --format=%B | beagle notes add - --project PR-00012

beagle time add PR-00012 1h30m --note "Site visit"
beagle time list

beagle search harbour
```

A record can be named by its reference (`PR-00012`, `TSK-00042`), by its name,
or by its id. A name that matches more than one record is refused, not guessed.

Dates are shown and typed day first, `26/11/2026`. `today`, `tomorrow` and
`yesterday` work too. `--json` prints dates as the server holds them, `2026-11-26`.

### Full screen

```sh
beagle tui
```

Your tasks, customers, contacts and projects in one full-screen view. It opens
on the tasks that are overdue or due soon. A due day that has passed is shown
in red, and today's in amber. In a wide window the row under the cursor is
shown on a card beside the list, and a project opens with how many of its tasks
and phases are done.

| Key | Does |
|---|---|
| `1` `2` `3` `4` `5` | Home, Customers, Projects, Tasks, Contacts |
| `↑` `↓` or `j` `k` | move; `g` and `G` jump to the first and last row |
| `enter` | open the row; `esc` goes back |
| `tab` | next tab on a customer or project |
| `/` | search customers, projects and tasks, and jump to one |
| `f` | filter the list in view |
| `n` | new task (on a project or customer screen, it is linked to it) |
| `x` | complete or reopen the task under the cursor |
| `a` | add a one-line note to the customer or project; `e` writes it in `$EDITOR` |
| `t` | log time on the project |
| `r` | refresh; `:` lists every command; `?` shows the keys; `q` quits |

It needs a terminal. In a script or a pipe, use the commands above.

### Scripts

Every command takes `--json` and then prints the server's answer unchanged. An
error is printed as JSON on standard error.

```sh
beagle tasks list --today --json | jq -r '.data[].name'
```

| Exit code | Meaning |
|-----------|---------|
| 0 | Done |
| 1 | Something went wrong |
| 2 | The command was mistyped |
| 3 | Not signed in, or the session has ended |
| 4 | No such record |
| 5 | You are not allowed to do that |
| 6 | Rate limited |
| 7 | The server did not accept the values |
| 8 | The server could not be reached |

### Another server

`--host`, or the `BEAGLE_HOST` environment variable, points one command at
another server; `beagle login --host …` makes it the default. Only `https`
addresses are accepted, except on this machine.

## Development

```sh
go test ./...
go vet ./...
```

### Releasing

Push a tag and GitHub Actions does the rest: it builds every platform with
[GoReleaser](https://goreleaser.com) and publishes the archives,
`checksums.txt` and the install scripts as a release.

```sh
git tag v1.2.3 && git push origin v1.2.3
```

To see what a release would contain without publishing anything:

```sh
go run github.com/goreleaser/goreleaser/v2@latest release --snapshot --clean
```

`internal/api/testdata` holds recorded answers from a Beagle CRM server, with
the personal details replaced, and the API description they are checked
against. To run the read-only commands against a real server you are signed in
to:

```sh
BEAGLE_HOST=https://beta.beaglecrm.uk go test -tags integration -run Integration ./internal/cli
```

## Credits

The approach to sign-in and token storage (a loopback redirect with PKCE, one
keychain value per server, and a lock file held across a token refresh) follows
[basecamp/hey-cli](https://github.com/basecamp/hey-cli), which is MIT licensed.

## Licence

MIT. See [LICENSE](LICENSE).
