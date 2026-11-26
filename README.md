# beagle

[Beagle CRM](https://beaglecrm.uk) from the terminal: look up customers and
projects, add tasks and notes, and log time, by hand or from a script.

## Install

There are no published builds yet. With Go 1.26 or later:

```sh
go install github.com/BeagleSoftwareUK/beagle-cli/cmd/beagle@latest
```

That puts `beagle` in `~/go/bin`. If your shell answers `command not found`,
add that folder to your `PATH` (for zsh, in `~/.zshrc`) and open a new terminal:

```sh
export PATH="$HOME/go/bin:$PATH"
```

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

Your tasks, customers and projects in one full-screen view. It opens on the tasks that are
overdue or due soon.

| Key | Does |
|---|---|
| `1` `2` `3` `4` | Home, Customers, Projects, Tasks |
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
