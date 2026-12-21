# airo

> [!CAUTION]
> **Early alpha.** Commands and flags may change.

`airo` is the command-line tool of the Airo platform: sign in, switch between tenants and projects, talk to an
agent, see your sessions, manage the resources of your project, install a project's MCPs into Claude Code, and give a local port a URL.
Each command reads and writes Kubernetes resources as you, so everything it
does to a resource can also be done with `kubectl`, and you do not need
`kubectl` to use it.

Run `airo -h` for commands grouped by task and `airo options` for global
flags such as `--tenant` and `--project`. Each command has its own help,
for example `airo login -h` for first-time setup. Once signed in, run
`airo project list` to find your projects and `airo agent list` to see the
agents in your current project.

## Install

**Install and update the stable release with Homebrew, on macOS and Linux.**

```sh
brew install airohq/tap/airo
brew upgrade airo        # update
airo --version
```

Homebrew installs shell completions for zsh, Bash, fish and PowerShell.
In a new shell with completion enabled, Tab completes commands, flags and
the names of what exists, as kubectl's completion does:

```sh
airo <Tab>                  # commands, and the kinds the cluster serves
airo agent describe <Tab>   # the agents of the current project
airo chat --agent <Tab>     # the same, for a flag
airo --project <Tab>        # the projects of the current tenant
airo tenant <Tab>           # your tenants
airo account <Tab>          # your accounts, from the kubeconfig
airo configmaps get <Tab>   # names of any kind
airo session view <Tab>     # your sessions, newest first, with the first prompt
airo agent skill remove --agent reviewer <Tab>   # the agent's skills
```

A skill, an MCP that `airo agent mcp remove` takes, and a session for
`airo chat --resume`, belongs to one agent: these
complete from the agent `--agent` names, or from the project's only agent.
With several agents and no `--agent`, Tab offers nothing and the shell beeps,
because a name from one agent would not exist in another named later.

Tab offers files only where a path goes, such as `--prompt-file` and
`-f`, and directories for `--workspace`. A new name, as in `airo agent
create <Tab>`, and free text, such as `--prompt`, offer nothing.

Names come from the cluster as you, in the tenant and project the command
would use, including `--tenant` and `--project` typed earlier on the line.
A completion waits at most five seconds and never starts a sign-in: when
your sign-in has expired, Tab offers no names until you run `airo login`.
For shell setup, see [Homebrew's completion guide](https://docs.brew.sh/Shell-Completion).
After `go install`, load the completion yourself, for example with
`source <(airo completion zsh)` in `~/.zshrc`; `airo completion -h` covers
the other shells.

The binaries are also on the [releases](https://github.com/airohq/airo-cli/releases) page.

**To follow `main`, install with Go.** Run the same command again to update.

```sh
go install github.com/airohq/airo-cli/cmd/airo@main
```

## Sign in

**`airo login` signs you in through the browser.** The first time, pass where
the platform is. The platform's admin gives you the four values, and they
stay in your kubeconfig.

```sh
# the first time
airo login --server https://api.example.com:6443 --certificate-authority ca.crt \
  --issuer https://login.example.com/ --client-id abc123

airo login                       # sign in again, for example after a new role
```

```text
Open https://login.example.com/activate?user_code=ABCD-EFGH
and confirm the code ABCD-EFGH
Signed in as anna@example.com
Tenant:  acme
Project: acme-default
  groups:    tenant-users, tenant:acme
```

You work as an **account**, in a **tenant**, in a **project**:

| | Is | Switch for later commands | For one command |
| --- | --- | --- | --- |
| Account | Who you signed in as, such as your company or personal email | `airo account NAME` | `--account` |
| Tenant | Where you work: your organization on the platform | `airo tenant NAME` | `--tenant` |
| Project | Which project of the tenant | `airo project NAME` | `--project` |

**Whoever confirms the sign-in in the browser is the account.** Signing in
again as a known account refreshes it, and as someone else adds a second
account next to the first. The browser remembers who signed in last, so use
a private window to sign in as another person. `airo login --account NAME`
signs in again as that account only, and refuses anyone else.

**An account is named after your email address.** `airo login --name admin`
names it `admin` instead, and a later `airo login --name NAME` renames it.
Signing in again without `--name` keeps the name. Another person's account
keeps its name: choose another one.

Platform admins can create a tenant through the Kubernetes API. Creating
one with `airo` requests an immediate identity sync. If the request fails,
`airo` warns you and the platform still runs its scheduled sync. The
`--wait` flag waits only for the default project and platform namespace.
Creating a tenant does not grant membership or change the current project.

**Each tenant your account belongs to is added**, and each remembers its
project. With several, `airo login` asks which one to work in, with the last
one marked. In scripts, use `airo login --tenant NAME`; without a terminal, a
later login keeps the last tenant. Each login writes the account's tenants
again: a new tenant is added, and one the account has left is removed.

Airo keeps each account's tokens in your cache directory and refreshes them.
Keep `airo` on your `PATH` so kubectl can run the credential plugin. Use
`KUBECONFIG` or `--kubeconfig` to select a file. `airo logout` removes the
current account, its tokens and its tenants from this machine.

| Flag | The first sign-in's value |
| --- | --- |
| `--server` | The API server's address |
| `--certificate-authority` | The file with the API server's certificate authority. `--certificate-authority-data` takes it as base64 instead. Neither is needed when the certificate is publicly trusted |
| `--issuer` | The OIDC issuer's URL |
| `--client-id` | The OIDC client ID |

## Switching account, tenant and project

**`airo account`, `airo tenant` and `airo project` work the same way.** Each
switches one thing for every later command of `airo` and `kubectl`, including
in other terminals that share the kubeconfig.

| Command | What happens |
| --- | --- |
| `airo account`, `airo tenant`, `airo project` | Shows an inline list with the current one selected. Use the arrow keys or type to filter, Enter to choose, and Esc to cancel. Plain terminals show numbered choices. Where nobody can answer, such as in a script, it stops and lists the names |
| `… NAME` | Switches to it and prints the account, tenant and project your commands now work in. If it is the current one, it says so |
| `… -` | Switches back to the one you last switched away from: the previous account, the account's previous tenant, or the tenant's previous project. Twice brings you back. `airo` keeps their names in your cache directory |
| `… list` | Lists the choices with `*` on the current one: your accounts and their tenants, the tenants you can work in and each one's project, or the tenant's projects. For tenants and projects, `-o`, `-l` or another flag of the list prints the cluster's objects instead |

```console
$ airo tenant beta
Account: anna@example.com
Tenant:  beta
Project: beta-api

$ airo tenant list
CURRENT   TENANT   PROJECT
          acme     acme-web
*         beta     beta-api
```

`airo tenant list` and its picker show every tenant you can read: your own,
or all of them for a platform admin. The project column is the project the
account last used in each tenant, and is empty for a tenant it has not
worked in yet.

```sh
airo tenant list                          # find accessible tenants
airo tenant acme                          # switch and restore its project
airo project acme-web                     # remember this project for Acme
airo tenant beta                          # switch within the same account
airo agent list --tenant acme             # use acme-web for this invocation
airo agent list --tenant beta --project beta-api
airo status                               # show the saved working selection
```

`airo tenant NAME` and `airo project NAME` change where subsequent Airo
and kubectl commands run, including in other terminals sharing the kubeconfig.
On a first visit, the tenant starts in its accessible `<tenant>-default`
project. If the tenant has no default or its remembered project is gone,
choose one with `airo project`. You can list or create projects before choosing one.

For a single resource operation, `--tenant` uses that tenant's remembered
project and `--project` overrides it. The next command uses your saved selection.
`-A` lists every project of the tenant, and `-T` every tenant
([Resources](#resources)). Airo checks project ownership
using the platform's tenant label. The cluster
authorizes every request as your signed-in identity.

**`airo account` switches who your commands run as**, and returns to the
tenant and project you last used as that account. `airo tenant` always
switches within the current account; a tenant that another of your accounts
belongs to says so:

```sh
airo account                              # choose from a picker
airo account erno@example.com             # switch, back to its last tenant
airo account -                            # back to the previous account
airo account list                         # your accounts and their tenants
airo tenant gamma --account bob@example.com   # switch both at once
airo agent list --account bob@example.com     # one command as another account
airo logout bob@example.com               # remove an account from this machine
```

**An account without a tenant, such as a platform admin's, works across the
cluster.** A command that works in a project then needs `--tenant` or
`--project`, or a tenant chosen with `airo tenant NAME`. A later `airo login`
returns to the tenant the admin last chose. When another of your accounts
already works in that tenant, the admin's entry for it is separate, and the
other account's stays as it is.

## Project

**`airo project` switches the project your commands work in**, for every
later command of `airo` and `kubectl`. A project is a namespace of the
platform, and each tenant remembers the project you last switched to.

```sh
airo project             # choose from a picker
airo project acme-web    # switch to the project acme-web
airo project -           # switch back to the previous one
airo project list
airo project create acme-web
airo project delete acme-web
```

```text
CURRENT   PROJECT        TENANT
          acme-default   acme
*         acme-web       acme
```

Switching works as for accounts and tenants ([above](#switching-account-tenant-and-project)).
The name must be one of your projects.

| Command | What happens |
| --- | --- |
| `airo project create NAME` | Creates the project, and returns when the platform lists it, so `airo project NAME` takes it. It does not switch to it |
| `airo project delete NAME` | Deletes the project and everything in it. If your commands work in it, they switch to the project you were in before, as `airo project -`, or else to your default project, as `airo login` chooses it |

With a tenant selected, the project list and picker show its projects.
`airo project create airohq-test --tenant airohq` sets the
`capsule.clastix.io/tenant` label on the new project, including when a
platform admin creates the tenant's first project. After `airo tenant airohq`,
the shorter `airo project create airohq-test` sets the same label.

**The platform decides which projects you may create and delete.** A
customer's name must start with the tenant's name and a dash, such as
`acme-`, and a tenant has a limited number of projects. The default project,
such as `acme-default`, cannot be deleted. When the platform refuses, `airo`
prints its reason.

A project named like a verb goes after `--`, as in `airo project -- list`.

## Status and identity

**`airo status` shows where you are working and checks your connection.**

```sh
airo status
airo status --tenant acme         # inspect another tenant
airo status --project acme-web    # inspect another project
```

```text
Account:     anna@example.com
Username:    auth0:abc123
Tenant:      acme
Project:     acme-default
Server:      https://api.example.com:6443
Connection:  Connected
```

Status prints the account, its username, the selected tenant and project,
the server, and the result of the identity check. The username is the
cluster's name for the account, as `kubectl auth whoami` prints it, and the
name a role binding grants access to. An account without a tenant shows
`none`. A failed check reports an unverified connection and exits
nonzero. Use `airo project list` to see the accessible projects.

**`airo whoami` shows your account, username, tenants and groups**, like
`kubectl auth whoami` with tenant membership included.

```sh
airo whoami
```

```text
Account:   anna@example.com
Username:  auth0:abc123
Tenant:    acme
Groups:    tenant-users, tenant:acme, system:authenticated
```

Both commands ask the Kubernetes API for your identity using a
`SelfSubjectReview`, with the credentials and impersonation flags of this
invocation. Tenant names come from the returned `tenant:<name>` groups. The shared `tenant-users` group names no tenant.
All tenant memberships are shown when there is more than one; `none` means
there is no customer group, such as for a platform admin. Groups are shown
as returned by the API, or `none` when empty. An identity check that fails
makes either command exit nonzero.

## Tenant details

`airo tenant view` lists your tenant's solutions and capabilities in separate tables.
A command that needs some of them starts its help, and its section below,
with `Required capabilities:` or `Required solutions:`. The cluster enforces
them. When it refuses such a command, the error names the capability to ask a
tenant administrator for and keeps the cluster's own message, for example
`project acme-web does not allow agents: ask a tenant administrator to enable
the agents capability: …`.
The command uses the selected tenant, or your sole membership.
Use `airo tenant view NAME` to see another tenant, as a platform admin can
for any tenant.

```console
$ airo tenant view
Tenant: acme

SOLUTION  STATE
adlc      enabled

CAPABILITY  STATE
agents      enabled
tunnels     disabled
```

Each table lists its Tenant labels in alphabetical order. Solutions use
`solutions.airohq.dev/<name>` and capabilities use `capabilities.airohq.dev/<name>`.
A value of `"true"` shows as enabled. Any other value shows as disabled.

## Resources

**Every kind of resource in the cluster is a noun with `list`, `get`, `describe`, `edit` and
`delete`**, including custom resources added after this CLI was built.
`airo RESOURCE` or `airo RESOURCE -h`, such as `airo configmap -h`, shows
those verbs for the kind, as `airo agent -h` shows the agent's.
`airo RESOURCE list` and `airo RESOURCE get` both run the equivalent of
`kubectl get RESOURCE`. Add a name to `get` to show one object. Both verbs
use kubectl's Go library for discovery, server-provided columns, pagination,
and output formatting, using your kubeconfig credentials and permissions.

`airo RESOURCE describe NAME` uses the same describers as `kubectl describe`.
For custom resources it renders the fields returned by the API. An exact name
match includes related events when available. Use `--show-events=false` to
omit them. If the exact name is missing, kubectl tries it as a name prefix.

`airo RESOURCE delete NAME` uses kubectl to delete one named object and
waits for deletion by default. Use `--wait=false` to return when the API
accepts the request, or `--dry-run=server` to have the API check it without
deleting the object. A project dry run also preserves the selected project.

`airo RESOURCE edit NAME` runs `kubectl edit` on one named object: it opens
the object as YAML in the editor that `KUBE_EDITOR` or `EDITOR` names, or
`vi`, and saves the changes when the editor closes. Closing it without
changes changes nothing. When the cluster refuses a change, the editor
opens again with the reason at the top; when the object changed meanwhile,
your version stays in a temporary file. `-o json` edits JSON instead, and
`--output-patch` prints the patch that was sent.

**A list keeps to your tenant.** An account that belongs to several tenants
may read all of them, and the platform answers a list with every one's
objects. `list`, and `get` without a name, show only what belongs to the
selected tenant: a namespaced object in one of its projects, and a
cluster-scoped object whose `airohq.dev/tenant` label names it, or that no
tenant owns. `-A` (`--all-projects`, or kubectl's `--all-namespaces`) lists
every project of the tenant, with a `PROJECT` column. `-T`
(`--all-tenants`) lists every tenant you may read, with a `TENANT` column;
both together list everything. `get NAME` shows the named object wherever
it belongs. An account without a tenant, such as a platform admin's, lists
as kubectl does.

```sh
airo agent list                    # in your project
airo agent list -A                 # in every project of your tenant
airo agent list -A -T              # in every project of every tenant
airo connections.airohq.dev list   # your tenant's connections
airo connections.airohq.dev list -T  # every tenant's, with a TENANT column
airo agent get my-agent            # one row
airo agent get my-agent -o yaml    # the whole resource, or -o json
airo agent describe my-agent       # details and related events
airo pods get -o wide              # include the API's additional columns
airo agent edit my-agent           # change it in your editor
EDITOR=nano airo tunnel edit web   # with another editor
airo agent delete my-agent
airo create -f agent.yaml          # create once, including custom resource kinds
airo apply -f agent.yaml           # create or update from a file, a directory, a URL or -
```

`airo create -f FILE` uses kubectl to create the resources in a YAML or JSON
manifest. An existing object returns an AlreadyExists error. Use
`airo create -f -` to read standard input or add `--dry-run=server -o yaml`
to see what the API would accept.

**A noun works in the singular and the plural.** `airo agents list` is `airo
agent list`, and the same holds for `airo sessions` and `airo tunnels`.

**A kind takes the names kubectl takes**: `agent`, `agents`, a short name, or
`agents.api.kagent.dev` when two groups have the same kind or a resource
shares a name with an Airo command. The short names come from the cluster,
as for kubectl: `airo mc list` lists ModelConfigs. A name of a kind that
has an airo command runs that command, so `airo tunnels.tunnels.airohq.dev
list` is `airo tunnel list`, and so is a short name the Tunnel kind gets.
`airo api-resources` lists every kind with its short names and the airo
command that owns it, and a command's help names its kind's short names:
`airo tenant -h` shows `Aliases: tenant, tenants, tnt`.
`airo apply` is a
server-side apply with the field manager `airo`.

### Look up resource fields

**Use `airo explain` to read the field descriptions the cluster publishes.**
Choose a kind from `airo api-resources` and follow a field path with dots.

```sh
airo explain agent
airo explain agent.spec.harnessRef
airo explain agent.spec --recursive --max-depth=2
```

Add `--api-version=GROUP/VERSION` to look up a specific API version.

### See what a command would do

**Every command that creates or changes resources takes `--dry-run`**, as
kubectl's do: `agent create`, `agent update`, `agent serve`, `agent skill
add`, `upgrade` and `remove`, `agent mcp add` and `remove`, `project create`, `connection create`, `trigger create`, `mcp create`, `tunnel` and `tunnel
create`. Add `-o yaml` or `-o json` to see the resources themselves, as the
command would send them, in the order it would create them. It is a way to
learn what a command means in Kubernetes terms:

```console
$ airo agent create laptop --local --prompt "You code." --dry-run=server
agent.api.kagent.dev/laptop created (server dry run)
tunnel.tunnels.airohq.dev/laptop created (server dry run)
egresspolicy.api.kagent.dev/laptop created (server dry run)
role.rbac.authorization.k8s.io/airo-local-call-0b047738-… created (server dry run)
rolebinding.rbac.authorization.k8s.io/laptop created (server dry run)
harness.api.kagent.dev/laptop created (server dry run)

$ airo agent skill add anthropics/skills@pdf -a reviewer --dry-run=server -o yaml
```

`--dry-run=server` has the cluster check each write without keeping it, so
you see the API's defaults, the labels the platform adds, and the refusal
the real run would get, such as a full project quota. `--dry-run=client`
sends nothing. Either way the command still reads what it needs, such as the
project's default harness, and asks what it would ask. It stops before it
would wait or serve.

Where a dry run differs from the real run, a note on standard error says so.
A Tunnel's URL, which the cluster gives a Tunnel once it exists, stands in
as `https://NAME.tunnel.invalid`. A resource that refers to another one of
the same dry run, as a RoleBinding refers to its Role, cannot be checked by
the cluster, so it is shown as airo would send it.

### Wait until it is ready

**`--wait` waits until the resources a command made are ready**, as `kubectl
wait --for=condition=Ready` does: until each one's Ready condition is True
for its current generation. `airo agent create`, `airo agent update`, `airo
connection create`, `airo trigger create` and `airo mcp create` take it.

```sh
airo trigger create --connection acme-slack --agent assistant --on mention --wait
airo agent create reviewer --prompt-file prompt.md --wait --timeout 10m
```

| Flag | Default | Meaning |
| --- | --- | --- |
| `--wait` | true in a terminal's wizard, false in scripts | Wait until the resources are ready |
| `--timeout` | `5m` | How long to wait |

Without `--wait`, a script's command ends when the cluster has the
resources, as `kubectl create` does. `list`, `get` and `describe` show
whether they are ready, and `airo chat` waits for its agent itself. A wait
that times out, or a resource the cluster refuses, such as a Trigger whose
filter does not compile, fails the command with the cluster's reason. The
resource stays either way: the cluster's state is behind, not the resource.

**A wizard waits by default, with a spinner**, and stops early where waiting
would not help: when the resource waits for a person, such as a Connection
for its install, or at the timeout or Ctrl-C. It then says why the resource
is not ready, and ends without an error, with the command that shows more.
`--wait=false` turns the wait off.

```text
  ! not ready: open the install link
It works once it is ready. See why with:
airo connection describe acme-slack
```

## Chat

Required capabilities: agents

**`airo chat` sends a prompt to an agent of your project and prints the
answer as it arrives.** The prompt starts a new session. If you used
`airo agent [PROMPT]` in an earlier release, use `airo chat [PROMPT]` now.

```sh
airo chat "Why does the build fail?"    # a new session
airo chat -c "Fix it."                  # the next prompt of the same session
airo chat                               # a conversation, on a terminal
```

```text
The build fails in the step lint: main.go has an unused import.

Resume this session with:
airo chat -a reviewer -r 7c9e6679-7425-40de-944b-e07fc1f90ae7
```

| Argument or flag | Default | Meaning |
| --- | --- | --- |
| `PROMPT` | a conversation | What to ask the agent. Without it, Enter sends a prompt of one session, until Ctrl-D on an empty prompt. Input that is not a terminal, such as a pipe, is one prompt |
| `-a`, `--agent` | see below | The Agent's name |
| `-c`, `--continue` | off | Send the prompt to your last session with the agent |
| `-r`, `--resume` | none | Send the prompt to the session with this ID |
| `--file PATH` | none | Attach a local file to the first prompt. Repeat for more files |

**Files travel with one prompt.** The CLI sends each file's contents, name
and media type. The CLI holds the files and the encoded request in memory,
so large attachments can exhaust available memory. The platform or agent
may limit file sizes and formats.

```sh
airo chat --file report.pdf "Summarize this report"
airo chat -c --file revision.pdf "What changed?"
airo chat -r SESSION --file old.yaml --file new.yaml "Compare these settings"
```

With no prompt on a terminal, `--file` queues the file until you send your
first message. In the styled chat, check the names above the input before
pressing Enter. Recalling a prompt with Up restores only its text.
Saved conversations show attachment names when the agent returns them.

If an answer contains malformed JSON, chat stops reading the stream.
Use `airo session view` with the session ID to check how the turn ended.

**Without `--agent`, the cluster decides which agent answers.** `airo` takes
the first that applies:

1. The project's only Agent.
2. The Agent with the annotation `airohq.dev/default-agent: "true"`. When
   several have it, the one created last: mark your own agent to use it in
   place of the platform's `assistant`.
3. The one you choose inline on a terminal. Use the arrows or type to filter
   and press Enter. Plain terminals show numbered choices. Elsewhere the command stops and lists the names.

**`airo` waits until the agent can take a session, and says why it waits.**
It reads the Agent's `Ready` condition, such as in a new project, where the
agent's first snapshot takes a few minutes. When the project's endpoint declares a
credential readiness ConfigMap, `airo` also waits for it before sending the prompt. On a terminal a spinner shows
the reason and the time, and Ctrl-C stops the wait. Elsewhere each reason
is a line on standard error. An agent the cluster has turned down, such as
for a model its Harness cannot use, stops the command with the reason.

Once connected, chat watches the selected Agent and checks it before each
prompt. If the Agent is deleted, replaced under the same name, or loses
readiness, chat closes and reports the reason, including while a turn is
streaming.

```text
Waiting for agent assistant to become ready: waiting for the ActorTemplate golden snapshot
Agent assistant is ready.
```

**The first prompt of a session starts its sandbox in the cluster**, and so
does the first one after `--continue` or `--resume`, when the sandbox has
paused. The terminal chat's status line says `Waking up the agent` until
the answer starts. The agents' API does not tell a starting sandbox from a
thinking model, so later prompts show the agent's state instead.

**A session stays in the cluster after the command ends.** Nothing is
deleted. `--resume` takes the session's ID, which every run prints and
[`airo session list`](#session) shows.
`--continue` takes the last session this machine started or resumed with
the agent. `airo` remembers one ID for each agent in `airo/sessions.json` in
your cache directory.

With no prompt argument, `airo chat -r SESSION` and `airo chat -c` load the
saved conversation before taking your next prompt. Earlier answers render
as Markdown in the terminal chat, and Up and Down recall earlier prompts
too. Plain terminal conversations show the same history without styling.
History is a snapshot; resuming does not follow new output from a turn that
is already running. With an argument or piped input, only the new answer is
printed; use `airo session view SESSION` to read the saved conversation.

**On a terminal, the chat stays in your scrollback.** Answers render as
Markdown above the input, with a status and elapsed time while the agent
works. It uses your terminal's colours and never takes over the full screen.
Under the input, the status line shows the agent name, configured harness
and model without prefixes, separated by muted dots: lavender for the agent,
soft green for the harness and warm yellow for the model. The full session
ID stays muted on the right for copying. On narrower
terminals the ID moves to its own line. The model name comes from the
referenced ModelConfig; unreadable details show as unknown without blocking
the conversation. These are the Agent's current settings; resumed sessions
can still use an older revision. Routine keyboard guidance appears through
`/help`, while contextual hints explain actions such as interrupting a turn.
The prompt mark keeps its UI accent; hints and the agent's marker use a
readable neutral. These adapt to the terminal's reported
background and colour support, with separate tones for light and dark themes.
RGB and 256-colour terminals get shades adjusted for readable contrast;
limited or unreported colours fall back to the default foreground and
emphasis. Warning labels use muted amber when supported; success and error
labels keep the terminal's green and red. The UI accent stays on small
controls such as the prompt marker.

**Markdown has its own colours.** It uses Catppuccin Mocha for dark terminals
and Latte for light terminals, the same default theme family as Codex.
Headings use rose, peach and yellow; inline code is green without delimiter
backticks, links are blue,
and quotes are pink. Fenced code uses the full syntax theme, with distinct
colours for keywords, functions, strings and numbers. Comments remain
readable. Prose and typed text keep the terminal's foreground, and all
content inherits its background. If the terminal cannot report its colours,
Markdown uses neutral emphasis. Theme detection runs alongside the chat
without delaying input or sending a draft.

Numbered list markers are blue and bullet markers are teal. Wrapped lines
align under the item text, with nested lists indented four columns. Lists
keep their starting number, checkboxes and paragraph breaks.

Tables use bold yellow headers and muted horizontal rules, with open space
between columns. They preserve cell alignment and inline formatting, wrap
long prose, and switch to labelled records when columns cannot fit legibly.

In the styled chat, a blank line separates messages. Your messages start
with bold `› `, also used in the editable prompt; the agent's start with `• `.
Continuation lines align two columns in, including wrapped prompts and
Markdown lists or code blocks. Each marker appears once per message, also
while an answer streams or history reloads.
The closing hint is separated from the answer by a blank line.
`Resume this session with:` uses the chat's muted tone when available; the
command follows on its own line, with no indentation or prefix, ready to copy.
Both a single prompt and a conversation end with one resume command
carrying the session ID, without a separate `Session` line. The hint appears
when the command exits, not after every turn.

| Key | What it does in the terminal chat |
| --- | --- |
| Enter | Sends the prompt |
| Shift-Enter or Ctrl-J | Adds a new line; use Ctrl-J when your terminal cannot distinguish Shift-Enter |
| Ctrl-V | Pastes copied files, a screenshot or text. Linux needs `wl-paste` on Wayland or `xclip` on X11 |
| Ctrl-F | Attaches the path on the last line of the prompt. Type it or drag a file there first |
| Backspace | Removes the last attachment when the input is empty |
| Up, Down | Recalls sent prompts; Down past the newest restores your draft |
| Esc | Asks the agent to stop the current turn; the session stays open |
| Ctrl-C | Clears an idle draft; on an empty prompt or during a turn, explains how to leave |
| Ctrl-C twice | Leaves; a running turn continues in the cluster |
| Ctrl-D | Leaves when the prompt is empty |

**You can draft the next prompt while the agent works.** Enter keeps that
draft until the turn ends; press Enter again when ready to send it. Nothing
is sent automatically. `/help` shows the chat's help, and `/exit` leaves.
Other slash-prefixed prompts go to the agent unchanged. These two shortcuts
apply only in the chat input: `airo chat /help` sends `/help` to the agent.

**Leaving a running turn detaches, and the agent works on in the cluster.**
The command prints how to come back and exits without an error:

```text
Detached. The agent works on in the cluster.
Resume this session with:
airo chat -a reviewer -r 7c9e6679-7425-40de-944b-e07fc1f90ae7
```

**The answer goes to standard output and everything else to standard
error**, so the answer can be piped. The agent's tool calls are notes on
standard error, one line each, such as `Ran go test ./...`, and a failed one
says so. A tool call ends the agent's message before it, so what the agent
says before a step and its answer after it are separate messages. The command fails when the agent fails,
turns the prompt down or the turn is canceled. In a conversation it prints
the failure and takes the next prompt.

**Pipes keep the agent's original text.** The terminal chat requires stdin,
stdout and stderr to be terminals. `NO_COLOR` (even empty), `TERM=dumb`, or
redirected stderr selects the plain conversation, with one line per prompt
and no styling or redraws. In plain mode one Ctrl-C detaches. Redirected
stdout disables prompts and pickers: pass the prompt as an argument or on
stdin. For example, `airo chat "Explain the build" > answer.md` writes the
agent's Markdown directly to the file.

**The command talks to the agents' API as you**, with the
[A2A](https://a2a-protocol.org) protocol 1.0. A session is not a resource,
so this command does not go through the Kubernetes API alone:

| What | Where it comes from |
| --- | --- |
| The address | The key `url` of the ConfigMap `kagent` in your project. It must be `https` |
| The agent's endpoint | `<url>/agents/<namespace>/<agent>` |
| The caller | Your sign-in: the token `airo login` got, read again for every prompt |

A project without that ConfigMap has no agent endpoint. Ask a platform
admin.

## Agent

Required capabilities: agents

Run `airo agent` or `airo agents` to see the resource commands. To inspect an
agent, use `airo agent get NAME`. To talk to it, use `airo chat -a NAME`.

**`airo agent create` makes an agent from a prompt.** The wizard waits
until it is ready, and a script with `--wait` ([Wait until it is
ready](#wait-until-it-is-ready)).

```sh
airo agent create                  # choose a name, instructions and skills
airo agent create reviewer --prompt "You review pull requests."
airo agent create reviewer --prompt-file prompt.md --model opus-5.5 --harness claude
airo agent create reviewer --prompt-file prompt.md \
  --skill https://github.com/anthropics/skills/tree/main/skills/pdf
airo agent create triager --prompt "You triage issues." --mcp github-issues
airo agent list
airo agent delete reviewer
```

```text
Created agent my-project/reviewer
  harness:  claude (claude)
  model:    sonnet-5.5
  skill:    pdf  https://github.com/anthropics/skills//skills/pdf@e4bb5d960d87126ff3b3a8af1a104b7db67560ba
  ✓ ready
```

| Argument or flag | Default | Meaning |
| --- | --- | --- |
| `NAME` | prompted on a terminal | The Agent's name. Required in scripts |
| `--prompt` | none | The system prompt (`spec.template.inline.systemPrompt`) |
| `--prompt-file` | none | A file with the system prompt, or `-` for standard input |
| `--description` | none | What the agent is for, in a line (`spec.template.inline.description`) |
| `--model` | see below | The ModelConfig to use (`spec.template.inline.modelConfig.name`) |
| `--harness` | see below | The Harness that runs the agent (`spec.harnessRef.name`) |
| `--local` | off | Create a durable Agent and its dedicated private relay in the project |
| `--skill` | none | A skill's source, pinned to an immutable version (`spec.template.inline.skills`). Repeat for more. See [Skills](#skills) |
| `--mcp` | none | An MCP of the project whose tools the agent may use (`spec.template.inline.tools`). Repeat for more. Required capabilities: connections, mcp. See [MCPs of an agent](#mcps-of-an-agent) |

**The Harness and the ModelConfig exist in the project already.** The
platform puts them there, and `airo` creates neither. The wizard lists
harnesses and models directly below their questions. A muted keyboard guide appears beneath the choices.
Use ↑/↓ or type to filter, then press Enter. The
selected name stays beside the question as the wizard continues. Plain
terminals show numbered choices. A project default appears first and is marked `(default)`.
Passing `--harness` or `--model` supplies that choice directly.

The wizard normally selects the model first, then offers the harnesses
that can use it. It takes a sole matching harness automatically. With
`--harness`, the wizard limits providers and models to that harness.
Create and update reject a known mismatch before saving the agent.
Only models with current `Accepted=True` and `ResolvedRefs=True` conditions
are available. Pass `--model` to see why a specific model is unavailable.
With `--wait`, the CLI also reports compatibility failures from the controller.

On a custom Harness, set the annotation `models.airohq.dev/api-formats`
to a comma-separated list such as `messages,responses`. The CLI compares
it with `models.airohq.dev/api-format` on each ModelConfig. If either
annotation is absent or blank, the choice stays available. A match does
not guarantee the model supports every feature the agent needs.

A harness that runs its own image (`byo`) lets you skip the model or choose
one. The wizard then asks for skills, one at a time, until an empty answer.
Each answer is a skill's source, or words to search for, as in the wizard
of [`airo agent skill add`](#skills). In a project with MCPs it asks last
whether the agent may use them, with no as the default, and shows them as a
checklist with each MCP's Connection and tools. An MCP that agents cannot
use is shown as not available, with the reason, and cannot be checked.

In scripts, supply a name and `--prompt` or `--prompt-file`. For projects without Providers, an omitted harness or required model uses the project's only
choice or its annotated default (`airohq.dev/default-harness: "true"` or
`airohq.dev/default-model: "true"`). The newest default wins. If the choice
is ambiguous, the command lists the names and the flag to pass.

**The Agent has only the fields the flags set:**

```sh
kubectl apply -f - <<EOF
apiVersion: api.kagent.dev/v1alpha3
kind: Agent
metadata:
  name: reviewer
spec:
  harnessRef:
    name: claude
  template:
    inline:
      systemPrompt: You review pull requests.
      modelConfig:
        name: sonnet-5.5
EOF
```

**An agent the cluster turns down stays in the project.** The command stops
with the cluster's reason, such as a model its Harness cannot use. Delete the
agent, or change it with `airo agent update`. Other tools, an AgentTemplate
(`spec.template.ref`) and the other fields of an Agent go in a file for
`airo apply -f`, or change them with `airo agent edit NAME`.

**`airo agent update` changes an agent's settings.** The wizard waits until
it is ready again, and a script with `--wait`. Flags change only the
settings they name. Without flags, on
a terminal, it asks for each setting with the current value filled in, and
Enter keeps it. Without `NAME` it asks for the agent first.

```sh
airo agent update reviewer                     # asks, with the current values
airo agent update reviewer --model opus-5.5
airo agent update reviewer --prompt-file prompt.md --description "Reviews pull requests"
```

```text
Updated agent my-project/reviewer
  description:  Reviews pull requests
  model:        opus-5.5
  ✓ ready
```

| Flag | Changes |
| --- | --- |
| `--prompt`, `--prompt-file` | The system prompt. `--prompt-file -` reads standard input |
| `--description` | The description. `--description ""` removes it |
| `--harness` | The Harness |
| `--model` | The ModelConfig. `--model ""` removes it, which only a `byo` harness can do without |

The wizard offers the project's harnesses and models with the current one
marked `(current)`. Instructions of several lines open in your editor
(`KUBE_EDITOR` or `EDITOR`, as `airo agent edit` uses) when you choose to
change them. A local agent's harness is its relay, so `update` leaves it.
Skills change with [`airo agent skill`](#skills), and MCPs with [`airo agent
mcp`](#mcps-of-an-agent). Setting values the agent already has changes nothing, and says
so.

### MCPs of an agent

Required capabilities: agents, connections, mcp

**`--mcp NAME` gives the agent the tools of an [MCP](#mcp) of its project.**
The agent calls them as the connector's app, such as a GitHub App, not as a
person, and needs no credential of its own. Every agent of the project may
use the project's MCPs.

```sh
airo mcp list
airo agent create triager --prompt "You triage issues." --mcp github-issues --mcp slack
```

```text
Created agent my-project/triager
  harness:  claude (claude)
  model:    sonnet-5.5
  mcp:      github-issues  acme-github, tools: list_issues, issue_read
  mcp:      slack  acme-slack, all tools
```

The platform keeps a server for each MCP under the MCP's name, and the
Agent names it in its tools:

```yaml
spec:
  template:
    inline:
      tools:
        - mcp:
            server:
              kind: RemoteMCPServer
              name: github-issues
```

| Case | What happens |
| --- | --- |
| The project has no MCP of that name | The command fails before it creates anything, and names `airo mcp list` |
| The MCP is not ready | The agent is created, and a line marked `!` says why the MCP is not ready. The agent can use it once it is |
| Agents cannot use the MCP | The command fails before it creates anything, and says why. [`airo mcp list`](#mcp) shows who can use each MCP in `CALLERS` |
| The same name twice | One entry |
| No `--mcp` in a script | The agent gets no MCP |

**`airo agent mcp` lists, adds and removes the MCPs of an agent you
have.** Each verb acts on the agent named with `--agent` (`-a`). It has no
default agent, as with [`airo agent skill`](#skills): without `--agent`,
`airo` asks on a terminal and fails elsewhere. `add` without an MCP asks
which of the project's MCPs to add, of those that agents can use.

```sh
airo agent mcp add github-issues -a triager
airo agent mcp list -a triager
airo agent mcp remove github-issues -a triager
```

```console
$ airo agent mcp add github-issues -a triager
Added mcp github-issues to agent my-project/triager
  mcp:      github-issues  acme-github, tools: list_issues, issue_read

$ airo agent mcp list -a triager
NAME            CONNECTION    TOOLS   READY
github-issues   acme-github   2       True
```

| Case | What happens |
| --- | --- |
| `add` an MCP the project lacks | The command fails, and names `airo mcp list` |
| `add` an MCP the agent uses already | Nothing changes, and the command says so |
| `add` an MCP that is not ready | It is added, and a line marked `!` says why it is not ready |
| `add` an MCP that agents cannot use | The command fails, and says why |
| `remove` an MCP the project no longer has | It is removed. `list` shows such an MCP as `no such mcp` |
| The agent has tools that are no MCP of the project | The verbs leave them, and `list` does not show them |
| The agent takes its tools from an AgentTemplate | The verbs fail: change the template with `airo apply -f` |

`add` and `remove` wait until the cluster runs the changed agent.

### Skills

Required capabilities: agents, except for `search`

**`airo agent skill` lists, adds, upgrades and removes an agent's skills.**
Each verb but `search` acts on the agent named with `--agent` (`-a`). Unlike `airo chat`,
it has no default agent, because the verbs change the agent: without
`--agent`, `airo` asks on a terminal and fails elsewhere. A bare
`airo agent skill add` asks for the skill's source, then for the agent.

```sh
airo agent skill add anthropics/skills@frontend-design -a designer
airo agent skill add https://github.com/anthropics/skills/tree/main/skills/pdf -a writer
airo agent skill add docs=https://git.example.com/team/skills//docs@v1.2 -a writer
airo agent skill list -a writer
airo agent skill upgrade pdf -a writer
airo agent skill upgrade docs --version v1.3 -a writer
airo agent skill remove pdf -a writer
```

```text
NAME   VERSION   SOURCE
pdf    default   https://github.com/anthropics/skills//skills/pdf@e4bb5d960d87126ff3b3a8af1a104b7db67560ba
docs   v1.2      https://git.example.com/team/skills//docs@0c5b6f0d2e8a4b7c9d1e3f5a7b9c0d2e4f6a8b0c
```

A source is a Git repository or an OCI image, the same for `--skill` of
`airo agent create`:

| Source | Example |
| --- | --- |
| A GitHub repository | `OWNER/REPO[/PATH][@SKILL\|@VERSION]`, `OWNER/REPO#REF[@SKILL]`, `github:OWNER/REPO` |
| A GitHub page | `https://github.com/OWNER/REPO/tree/REF/PATH`, or a `SKILL.md`'s `blob` page |
| Any Git host | `https://HOST/REPO[//PATH][@VERSION]`, `gitlab:OWNER/REPO`, `git@HOST:OWNER/REPO` |
| An OCI image | `oci://IMAGE[:TAG\|@sha256:DIGEST][//PATH]` |

**`add` takes the commands of `npx skills add`.** A skill's page often shows
one: replace `npx` with `airo agent`.

```sh
npx skills add https://github.com/openai/skills --skill security-best-practices
airo agent skills add https://github.com/openai/skills --skill security-best-practices -a reviewer
```

In a GitHub repository, `airo` finds a skill by the `name` in its
`SKILL.md`, as `npx skills` does. `OWNER/REPO@SKILL` and `--skill SKILL`
name one. A version such as `@v1.2.3`, or a full commit, pins the repository
instead, and `#REF` names any branch, tag or commit. A source that holds
several skills asks which one to add on a terminal, and fails elsewhere,
listing them.

| Flag of `add` | Does |
| --- | --- |
| `--skill NAME` | Adds the skill of that name. Repeat for more, or give `'*'` for all. No `-s`, which is kubectl's `--server` |
| `--all` | Adds every skill of the source |
| `--rename NAME` | Names the one skill added, as `NAME=SOURCE` does |
| `-y` | Accepted, so a copied command works. `airo` asks only for what is missing |

**`airo agent skill search QUERY` finds skills to add.** It asks
[skills.sh](https://skills.sh), the directory `npx skills find` searches,
for the skills that match every word, and prints the `SOURCE` that `add`
takes. It adds nothing, and needs no agent.

```sh
airo agent skills search frontend design
```

```text
NAME                       INSTALLS   SOURCE
frontend-design            1.2M       anthropics/skills@frontend-design
design-taste-frontend      813K       leonxlnx/taste-skill@design-taste-frontend
...
```

| Flag of `search` | Does |
| --- | --- |
| `--owner OWNER` | Keeps the skills of one GitHub owner, such as `anthropics` |
| `--source SOURCE` | Lists the skills in a repository instead, or under a path of it, by the names in their `SKILL.md` files. With a QUERY, only those whose names have its words |
| `--limit N` | Shows at most N skills, 25 by default |

```sh
airo agent skills search --source anthropics/skills
airo agent skills search security --source https://github.com/openai/skills
```

A query of a few words that finds few skills is asked again without each
word, as `npx skills find` does. skills.sh also lists skills that websites
publish rather than GitHub repositories. `airo` cannot add those yet, so
it leaves them out and says how many. skills.sh limits how often an address
may search.

On a terminal that shows hyperlinks, such as iTerm2, each name is a link:
to the skill's page on skills.sh, or with `--source` to its directory on
GitHub at the listed commit. Piped output stays plain text.

**The wizards of `add` and `airo agent create` search too.** A bare
`airo agent skill add` asks for a skill's source, or words to search for:
words show the matching skills to pick from, each linked to its page on
skills.sh.

Finding a skill by name works only in a GitHub repository. On another host,
give the skill's directory. A local directory does not work, because the
cluster fetches the skill. GitHub limits how often `airo` may list a
repository's files without signing in. A source with the skill's directory
needs no listing.

`NAME=SOURCE` or `--rename` names the skill in the agent. Otherwise the name
is the one in its `SKILL.md`, the path's last directory, or the
repository's name. The verbs take the aliases of `npx skills` too: `ls`,
`rm` and `update`.

**The Agent holds only immutable versions**, so `airo` pins a branch or a
tag to its commit, and an image tag to its digest, before it writes the
Agent. Without a version, a skill follows the default branch, or the image
tag `latest`. The version asked for is kept in the annotation
`airohq.dev/skill-versions`, and `upgrade` resolves it again: a branch moves
to its newest commit, while a tag or a commit stays. `--version` picks
another branch, tag, commit, image tag or digest, and later upgrades follow
it. Each change waits until the agent is ready again.

**The cluster fetches skills without credentials.** A Git repository must be
public. A private image works by its digest, `IMAGE@sha256:...`, if the
cluster can pull it. An agent that takes its behaviour from an AgentTemplate
gets its skills there: change the template with `airo apply -f`.

### Serve an agent on your machine

Required capabilities: agents, tunnels, local-agents

Run `airo agent serve` to create a temporary local Agent in a project with
the agents, tunnels and local-agents capabilities. Like `airo agent create
--local`, it creates the Agent and then its own relay: a same-name private
Tunnel, EgressPolicy and Harness, and a Role and RoleBinding for project
sessions to call that Tunnel, each owned by the Agent. Use `--name` to choose
the name, a DNS label, or omit it to generate one. The server prints
`Created temporary agent NAME`. Use that name with `airo chat -a NAME` in
another terminal in the same project. An existing Agent with that name causes
creation to fail. Without the local-agents capability, the project refuses
the relay and the CLI deletes the Agent it created.

```sh
airo agent serve --name demo
```

Ctrl-C deletes the temporary Agent. Kubernetes then deletes its relay.
Running `airo agent delete NAME` triggers the same cascade. While serving,
the CLI renews the Agent's `airohq.dev/expires` annotation every five minutes.
If the process dies, the janitor can delete the Agent 15 minutes after the
last renewal. Automatic Agent expiry requires the platform janitor to monitor
`agents.api.kagent.dev`. Several people can serve temporary Agents in one
project at the same time. By default each `serve` invocation
gets a fresh local workspace on its first turn, even when you use the same
`--name`. Files and coding-agent history survive idle worker restarts during
that invocation. Stopping `serve` removes its workspace volume. After a hard
kill, a later first turn in the same project and engine can reclaim the
volume once its Agent is gone. Provider credentials can be reused across invocations.

### Connect this machine to a durable Agent

Required capabilities: agents, tunnels, local-agents

For a durable Agent, use `--local` in a project with the agents, tunnels and
local-agents capabilities. The CLI
creates the Agent first, then its same-name private Tunnel, EgressPolicy and
Harness, and the Role and RoleBinding for project sessions to call this Tunnel.
Each child has the Agent as its sole owner. The Role is named after the Agent UID
so its binding can grant only that Tunnel's `call` permission. The relay uses
the worker pool, in whichever namespace it is, and the snapshot location of the
project's default or only Harness.

```sh
airo agent create reviewer --local --prompt "You review pull requests."
airo agent connect reviewer
```

Deleting the Agent with `airo agent delete reviewer` removes its relay
through Kubernetes garbage collection. If creation fails partway, the CLI
deletes the Agent it created. After a forced kill during setup, deleting the
Agent also cleans up its children. For a custom shared relay, use
an Agent manifest with explicit Harness and EgressPolicy references.

Use `airo chat -a reviewer` in a second terminal. Ctrl-C in the serving
terminal disconnects the machine. Run `airo agent connect reviewer` again to reconnect.
The Agent and Tunnel persist.

### Local sandbox settings

Both commands show help for the selected sandbox and harness. Under **Basic
Flags**, `--sandbox` selects the execution environment. The default is
`container`. Under **Container Sandbox Flags**, `--harness` selects the coding
agent. The default is `codex`. The **Codex Harness Args** or **Claude Harness Args** section
shows the default and an example override.

Use `--workspace PATH` to share an existing directory as the harness's working
copy. Both commands accept relative paths. With `--workspace .`, files the
harness edits are visible in your current directory and survive shutdown.
Harness state stays in the engine volume. When reconnecting to a durable
Agent, pass the directory again to use the same checkout.

```sh
airo agent serve --workspace .
airo agent connect reviewer --workspace ../backend
```

The container sandbox mounts the directory at `/work/workspace`. The engine
must have access to the same resolved host path. On native Linux, grant the
worker (UID/GID 10001) the filesystem access it needs. The coding agent can
change anything in that directory, so share only what it should work on.

Place native coding-agent arguments after `--`. They apply to each fresh
and resumed turn during this invocation. Put Airo settings such as `--image`
and `--idle-timeout` before `--`. The container worker must support native
arguments (see the development image example below).

```sh
airo agent serve --help
airo agent serve --harness claude --help
airo agent serve --idle-timeout 10s -- -c model_reasoning_effort=high
airo agent connect reviewer --harness claude -- --permission-mode acceptEdits --disallowedTools=Bash
```

Airo starts Codex with `codex exec --json --skip-git-repo-check -C <workspace>`
and defaults to `--sandbox danger-full-access`. On resume it supplies the session ID
and passes the selected sandbox mode through Codex configuration. Airo starts
Claude with `claude -p --output-format stream-json --verbose
--include-partial-messages`, so its answer streams as it is written, and
defaults to `--permission-mode bypassPermissions`. Each Claude turn starts clean: it reads
the workspace's project settings but not yours, runs no hooks and connects to
no MCP server (`--strict-mcp-config --setting-sources project`). Your own
`--setting-sources`, `--settings` or `--mcp-config` after the separator bring
them back. On resume it adds `--resume <session>`. Both harnesses
receive the prompt on stdin. An explicit native model
option overrides a model supplied by the Agent for this invocation.

#### The container is the security boundary

Nobody is there to approve a step during a turn, so by default the coding
agent runs every command and edit without asking: Codex with its own sandbox
off and Claude with no permission prompts. What protects your machine is the
worker container, which:

- runs as the unprivileged user 10001 with all Linux capabilities dropped and
  `no-new-privileges`
- has a read-only root filesystem; it can write only to its engine volume
  (`/work`), the `--workspace` directory you share, and `/tmp`
- sees no other host files, and no host credentials except the coding agent's
  own login
- is limited to 4 GiB of memory, 2 CPUs and 512 processes

The worker has network access, so the coding agent can reach the internet
and send anything it can read there, including files in the shared
workspace.

Codex's own sandbox does not work inside the container: it needs Linux user
namespaces, which the container's hardening denies, so with `--sandbox
read-only` or `--sandbox workspace-write` every shell command fails. To limit
what Claude does, pass another permission mode, such as
`-- --permission-mode plan` or `-- --permission-mode acceptEdits`, or tool
rules such as `--disallowedTools=Bash`.

The first turn starts a worker container. After a turn finishes, the worker
stays available for `--idle-timeout` (default `5m`). When that time elapses, the
server removes the container. The next turn starts a new one with the same
workspace. Temporary Agents keep files in their engine volume until `serve` exits.
Durable Agents keep theirs across `connect` invocations on the same engine.

Choose the coding agent with `--harness claude` or `--harness codex`.
`--sandbox` selects where it runs. The default and currently supported
sandbox is `container`. The original `--runner` spelling also works.
The native Codex `--sandbox` after the separator controls its filesystem
access inside that environment.

The `runner` Dockerfile target in `kagent-remote-harness` builds a single
worker image containing both Claude Code and Codex. That repository's
GitHub Actions publish it to `ghcr.io/airohq/kagent-remote-harness/runner`.
On the first turn of each `serve` or `connect` invocation, the embedded container
sandbox pulls the default `ghcr.io/airohq/kagent-remote-harness/runner:latest`,
even when the tag is cached. It uses the resolved image ID for the rest of
that invocation, including after idle timeouts. If the pull fails, the turn
reports the error and the next turn retries. Other `--image` values use a
worker image already present in the selected engine.
To test a development branch, build from the matching harness checkout:

```sh
docker build --target runner -t local/remote-harness:dev .
airo agent connect reviewer --harness codex --sandbox container --image local/remote-harness:dev
```

With the default worker, both commands prepare credentials before serving turns.
On the first interactive run, Codex prints a ChatGPT device code. For a Claude
subscription, select Claude Code.

```sh
airo agent serve --harness claude
```

Open the link from Claude Code in your browser and paste its authorization
code in the serving terminal when prompted. The sandbox keeps the selected
provider's credentials in a separate volume on the container engine. Later
runs on the same machine and engine reuse the login, including after a
temporary Agent's workspace is removed, and keep the tokens Claude Code
refreshes during turns. When the saved login has expired or was signed out,
the next `serve` or `connect` asks you to sign in again. A turn that fails
because Claude is no longer signed in says so; restart the command in a
terminal to sign in. To forget the login locally, stop the workers and run
`docker volume rm VOLUME` with the name printed at sign-in.

For unattended use, sign in once interactively or export a credential in
the serving shell. Codex accepts `CODEX_API_KEY` or `OPENAI_API_KEY`.
Claude Code accepts `CLAUDE_CODE_OAUTH_TOKEN` or `ANTHROPIC_API_KEY`.
`claude setup-token` prints a `CLAUDE_CODE_OAUTH_TOKEN` that lasts a year and
needs no refresh, but only makes model requests.
An exported credential takes precedence over a saved login. Custom images
handle their own sign-in.
Add `-v` or `--verbose` to see the image, credential variable names, turn
event types and recognized failure reasons on stderr. To select another Engine API socket,
set `DOCKER_HOST`.

The CLI embeds the supervisor from the `kagent-remote-harness/runner` Go
module. To test a supervisor change, update the dependency and rebuild the CLI.

The project needs an Agent with a remote Harness whose `spec.env` sets
`REMOTE_HARNESS_URL` to a private Tunnel's `status.callerURL`. The Agent's
EgressPolicy must inject its Substrate actor JWT into `Authorization` for
that origin, with the same URL as audience. Grant the actor `call` on that
Tunnel and the person serving it `connect`. The command reads the Agent,
Harness and Tunnel and opens the outbound connection. A single machine
should serve each runner Tunnel. A project-wide actor `call` grant lets
other authorized sessions in that project run turns here.

Ctrl-C stops serving and cancels an active local turn. For a durable Agent, reconnect with the
same Tunnel and engine to reuse the workspace. See the
[remote harness](https://github.com/airohq/kagent-remote-harness) for the
runner settings and execution boundary.

## Session

Required capabilities: agents

**`airo session` shows your sessions with the agents of your project.** A
session is a conversation with one agent. `airo chat` starts one and prints
its ID.

```sh
airo session list                # your sessions in the project, newest first
airo session list -a reviewer    # with one agent
airo session view SESSION        # the conversation
airo session cancel SESSION      # stop the turn that runs
```

```text
SESSION                                AGENT      LAST ACTIVE   STATE     FIRST PROMPT
7c9e6679-7425-40de-944b-e07fc1f90ae7   reviewer   5s            working   Why does the build fail?
0b0f8f0e-1c0f-4a43-9c58-3f2f1d0a7a11   coder      3h            done      Add a test for the parser.
```

| Command | What it does |
| --- | --- |
| `airo session list` | Lists your sessions. `LAST ACTIVE` is the time since the newest turn changed, and `STATE` is that turn's state |
| `airo session view SESSION` | Prints each prompt and the agent's answer, oldest first, with who wrote it and when, and then the session's state |
| `airo session cancel SESSION` | Stops the turn that is not over and prints what it canceled. The session stays and takes the next prompt. With no such turn it says so and succeeds |

| Flag | Default | Meaning |
| --- | --- | --- |
| `-a`, `--agent` | every agent | The Agent's name. Only that agent is asked, which is faster |
| `-o`, `--output` | a table or text | `json` or `yaml`, on `list` and `view` |

```text
Session 7c9e6679-7425-40de-944b-e07fc1f90ae7 with agent reviewer

You, 2026-11-17 09:20
  Why does the build fail?

Agent, 2026-11-17 09:20
  The build fails in the step lint: main.go has an unused import.

State: done, last active 25m ago

Resume this session with:
airo chat -a reviewer -r 7c9e6679-7425-40de-944b-e07fc1f90ae7
```

```text
Canceled the working turn of session 7c9e6679-7425-40de-944b-e07fc1f90ae7 with agent reviewer
  prompt: Why does the build fail?
  state:  canceled

The session stays.
Resume this session with:
airo chat -a reviewer -r 7c9e6679-7425-40de-944b-e07fc1f90ae7
```

**The ID in the list is the one every command takes**: `view`, `cancel` and
`airo chat -r`. The resume instructions go to standard error, using the
same format as the closing hint of `airo chat`.

| State | The newest turn |
| --- | --- |
| `queued`, `working` | The agent has it |
| `done` | The agent answered |
| `needs input`, `needs authorization` | The agent waits for you. `cancel` stops this turn too |
| `failed`, `canceled`, `rejected` | The turn ended without an answer |

**You see only your own sessions.** The agents' API keeps a session private
to the person who started it.

**A session is not a resource of the cluster**, so it has no `get` or
`delete`, and `kubectl` does not show it. The commands talk to the agents'
API as [`airo chat`](#chat) does, with the same address and sign-in.

**Without `--agent`, the commands ask every Agent of the project**, because
the API lists sessions for one agent at a time. An agent that does not answer
is a note on standard error, and the rest is printed.

## Tunnel

Required capabilities: tunnels

**`airo tunnel` gives a local port a URL in your project until you stop it**,
like ngrok.

```sh
airo tunnel 3000                       # reachable from the cluster, with a token
airo tunnel 3000 --public --no-auth    # a URL on the internet for anyone
```

```text
Tunnel my-project/sam-3000 forwards to localhost:3000
  public:  https://sam-3000.my-project.example.com
  cluster: http://sam-3000.my-project.svc.cluster.local
  callers: anyone who reaches the URL
```

| Argument or flag | Default | Meaning |
| --- | --- | --- |
| `PORT` or `HOST:PORT` | required | The local address to forward to. A port means `localhost` |
| `--name` | `<your username>-<port>` | The Tunnel's name, the first part of its URL |
| `--public` | off | Make the tunnel reachable from the internet too (`spec.public`) |
| `--no-auth` | off | Let callers in without a token (`spec.callerAuth: none`). Required capabilities: open-tunnels |

**The command creates a Tunnel, serves it, and deletes it on exit.** The
Tunnel it creates has only the fields the flags set, and an expiry:

```sh
kubectl apply -f - <<EOF
apiVersion: tunnels.airohq.dev/v1alpha1
kind: Tunnel
metadata:
  name: sam-3000
  annotations:
    airohq.dev/expires: "2026-11-16T12:15:00Z"   # 15 minutes ahead
spec:
  public: true
  callerAuth: none
EOF
```

**If the command is killed, the cluster deletes the Tunnel within about 15
minutes.** The command moves the expiry 15 minutes ahead every 5 minutes
while it runs. It stops with an error when the Tunnel is gone, such as after
the machine slept past the expiry. Run it again then.

**An existing Tunnel without an expiry is used as it is and stays after
exit.** The command refuses a `--public` or `--no-auth` that differs from it,
so it never exposes someone else's Tunnel. Two people who serve the same
Tunnel share its requests, which is why the default name holds your username.

**An existing Tunnel with an expiry is one a killed `airo tunnel` left
behind.** The command serves it as its own: it moves the expiry forward and
deletes the Tunnel on exit.

**Without `--no-auth`, a caller needs a Kubernetes token and the `call` verb
on the Tunnel.**

**`airo tunnel create` makes a Tunnel that stays**, for a URL that other
people and manifests rely on. On a terminal, omit the name to choose it
and answer the visibility and caller authentication questions. Press Enter
at both questions for a cluster-only URL that requires a token. Supplying
the name skips the wizard. Serve the tunnel with `--name`.

```sh
airo tunnel create                    # open the creation wizard
airo tunnel create my-app --public    # takes --public and --no-auth
airo tunnel 3000 --name my-app        # serves it, and leaves it on exit
airo tunnel list
airo tunnel delete my-app
```

## Connection

Required capabilities: connections

**`airo connection create` connects an account in an external system, such
as a Slack workspace, for the whole tenant.** Every project of the tenant
can use it, as Triggers do. On a terminal it asks for what the flags leave
out, offers to open the install link in your browser, and waits until the
account is connected.

```sh
airo connection create                        # open the creation wizard
airo connection create --connector slack      # name it acme-slack, print the install link
airo connection install acme-slack            # open its install link again, and wait
airo connection list
airo connection get acme-slack
airo connection delete acme-slack
airo connector list                           # the connectors the platform offers
```

```text
Creating connection in tenant acme

? Choose a connector › slack (Airo's Slack app)
? Name › acme-slack
Created connection acme-slack in tenant acme
  connector: slack
  install:   https://connect.example.com/connections/acme-slack/install
? Open the install link in your browser? (Y/n) › y
  ✓ ready
  account:   Acme
```

| Argument or flag | Default | Meaning |
| --- | --- | --- |
| `NAME` | `<tenant>-<connector>` | The Connection's name, which starts with the tenant's name and a hyphen |
| `--connector` | the cluster's only one | The cluster's Connector to connect with, such as `slack` or `cloudevents` (`spec.connectorRef`). It can't change later |
| `--slack-workspace` | any | For a connector of type `slack`, the ID of the only Slack workspace the install may choose, such as `T012AB3C4` (`spec.slack.teamID`) |

**A Connection is cluster-scoped and belongs to the tenant**, so the command
needs a tenant but no project. It creates only the fields the flags set,
and the tenant's label:

```sh
airo apply -f - <<EOF
apiVersion: airohq.dev/v1alpha1
kind: Connection
metadata:
  name: acme-slack
  labels:
    airohq.dev/tenant: acme
spec:
  connectorRef:
    name: slack
EOF
```

**The connectors are the cluster's Connectors**, which whoever runs the
platform adds, and every tenant may use: `airo connector list` and `airo
connector describe NAME` show them. The wizard offers them. `--connector`
takes any name, as the API does: a Connection whose Connector does not
exist, or is not ready, says so in its status, and works once the Connector
does.

**The command waits for the install link**, which the cluster writes into
the Connection's status. In a script it prints the link and ends, or with
`--wait` waits until someone has installed the app. Open the link to
finish. A `cloudevents` Connection prints its webhook instead, and gets
its token from a platform administrator. `airo connection get NAME` shows
whether a Connection is ready, and `airo connection describe NAME` the
reason and its events.

**`airo connection install NAME` opens the install link of a Connection
that exists**, and waits until its account is connected. Use it to finish
an install you left, to connect again after the app was removed from the
account, or to try again after an install was refused. In a script it
prints the link and ends, or with `--wait` waits. A connected Connection
has nothing to install: the command shows its account.

```text
Connection acme-slack
  install:   https://connect.example.com/connections/acme-slack/install
  ✓ ready
  account:   Acme
```

`airo connection` names the kind `connections.airohq.dev`, because another
group serves a kind named Connection too.

## Trigger

Required capabilities: agents, connections, triggers

**`airo trigger create` sends a Connection's events, such as mentions in
Slack, to an agent in your project**, and the agent's answers go back where
the event came from. On a terminal it asks for the connection, the agent,
which events, where replies go, and the name.

```sh
airo trigger create                                              # open the creation wizard
airo trigger create --connection acme-slack --agent assistant --on mention,thread,dm
airo trigger create helper --connection acme-slack --agent helper --on mention --reply channel
airo trigger create ci --connection acme-ci --agent fixer --filter 'event.type == "build.failed"'
airo trigger list
airo trigger describe assistant-slack-mention                    # Events: Sent, Replied, TaskCompleted
```

```text
Creating trigger in project acme-web

? Choose a connection › acme-slack (slack, Acme)
? Choose an agent › assistant (default)
? Events to send to the agent › mention, thread, dm
? Choose a reply mode › thread (default)
Each Trigger is named NAME-<preset>, such as assistant-slack-mention.
? Name › assistant-slack
Created trigger acme-web/assistant-slack-mention: mentions of the app in channels, by people
Created trigger acme-web/assistant-slack-thread: the rest of a thread after a mention, by people
Created trigger acme-web/assistant-slack-dm: direct messages to the app, by people
  connection: acme-slack
  agent:      assistant
```

| Argument or flag | Default | Meaning |
| --- | --- | --- |
| `NAME` | `<agent>-<connection without the tenant>` | The Trigger's name, or with several presets the start of each name, followed by `-<preset>` |
| `--connection` | the tenant's only one | The tenant's Connection whose events to take (`spec.connectionRef`) |
| `--agent` | the project's only one, or its default | The agent that gets them (`spec.target.agentRef`) |
| `--on` | asked on a terminal; in scripts this or `--filter` | The connector's presets of events, one Trigger for each, such as `mention,thread,dm` |
| `--filter` | | A CEL expression on `event` instead of `--on`, for one Trigger (`spec.filter`) |
| `--message` | the event as JSON | With `--filter`, a CEL expression for the text the agent gets (`spec.message`) |
| `--reply` | the connection's default | Where answers go: one of the Connection's reply modes, such as `thread` or `channel`, or `none` (`spec.reply.mode`) |

**The events come from the connector's presets.** The platform publishes
them in each Connector's status, with the Trigger fields that take them,
and airo copies those fields into one Trigger for each preset: `airo
connector describe slack` lists them. Slack's are:

| `--on` | Takes | Session |
| --- | --- | --- |
| `mention` | A person's mention of the app in a channel | The thread, which the mention starts |
| `thread` | A person's message in a thread outside DMs | Joins the thread's session when a mention started one (`session.create: Never`); the agent answers only when the message is meant for it |
| `dm` | A person's direct message to the app | The DM |
| `all` | Every event by people, not by bots | The event's conversation |

**airo takes no events you did not choose.** A script gives `--on` or
`--filter`, and the wizard shows a checklist of the presets with nothing
checked: Space checks, and Enter confirms.
Presets may overlap, as `all` does with the others: the platform delivers
an event once to each session, however many Triggers take it there.
Its last row, **Write a custom filter**, asks for a CEL filter instead of
presets. The
other fields of a Trigger, such as `limits.runsPerSessionPerHour` (20 turns
an hour by default, which also stops two agents that answer each other),
go in a file for `airo apply -f`.

**The wizard waits until the Triggers are ready, and a script with
`--wait`.** Without it the command ends when the cluster has them. `airo
trigger list` shows whether each is ready, and `airo trigger describe NAME`
why not, such as a Connection that is not installed yet or a filter that
does not compile. A Trigger is ready once what it waits for is.

## MCP

Required capabilities: agents, connections, mcp

**`airo mcp` lets the agent on your machine use the tools of a Connection's
service as you.** An MCP in a project says which tools of one of the
tenant's Connections may be used, such as reading GitHub issues. `airo mcp
install` adds it to Claude Code, and each call then goes through the
tenant's gateway with your own account at the service. An agent of the
project uses an MCP as the connector's app instead: see [MCPs of an
agent](#mcps-of-an-agent).

```sh
airo mcp create github-issues --connection acme-github --tools list_issues,issue_read
airo mcp list
airo mcp install github-issues     # links your account the first time, then adds it to Claude Code
airo mcp uninstall github-issues
```

```console
$ airo mcp list
NAME            CONNECTION    TOOLS   CALLERS   READY   ACCOUNT      INSTALLED
github-issues   acme-github   2       both      True    not linked   no
shop            acme-github   all     agents    True    -            no

$ airo mcp install github-issues
Linking your github account for mcp github-issues.
Open https://login.example.com/connect?ticket=…
and approve the link in the browser.
Linked.
Added "github-issues" to Claude Code.
```

| Command | What it does |
| --- | --- |
| `airo mcp create [NAME]` | Creates the MCP in the project. On a terminal it asks for a missing name or connection, for the tools, and for the resources where the connector can limit them |
| `airo mcp list` | Lists the project's MCPs, with what the table below explains. `-o`, `-A` or another flag of the list prints the cluster's objects instead |
| `airo mcp get NAME`, `describe NAME`, `edit NAME`, `delete NAME` | As for every kind. `delete` also removes the MCP from Claude Code when airo installed it |
| `airo mcp login NAME` | Links your account at the MCP's service. The browser opens, and you approve at the service. An account that is linked already stays as it is |
| `airo mcp logout NAME` | Removes the link to your account at the MCP's service |
| `airo mcp install NAME` | Checks that people can use the MCP and that it is ready, links your account if it is not linked, and adds the MCP to Claude Code for your user, under the MCP's name |
| `airo mcp uninstall NAME` | Removes the MCP from Claude Code. The MCP stays in the project, and your account stays linked |

| Argument or flag of `create` | Default | Meaning |
| --- | --- | --- |
| `NAME` | asked on a terminal | The MCP's name, which is also its name in Claude Code |
| `--connection` | the tenant's only one | The tenant's Connection whose tools to allow (`spec.connection`) |
| `--tools` | every tool, or asked on a terminal | The tools to allow, separated by commas (`spec.tools`) |
| `--resources` | the whole account, or asked on a terminal | The resources of the account to limit the MCP to, separated by commas (`spec.resources`). For GitHub they are repositories, such as `shop,web` |

**`--resources` limits an MCP to some of the account's resources.** The
service itself refuses the rest, whatever tool is called. The Connection's
connector says which callers it can limit, and only those can use the MCP.
GitHub can limit the project's agents and not a person's own account, so
`airo mcp install` refuses such an MCP there.

```console
$ airo mcp create shop --connection acme-github --resources shop,web
Created mcp acme-default/shop
  connection: acme-github
  tools:      all
  resources:  shop, web

Only the project's agents can use it. Give it to one with:
  airo agent mcp add shop --agent AGENT
```

| Case | What happens |
| --- | --- |
| The connector can limit no caller, or its service has no MCP endpoint | `--resources` fails before anything is created, and the wizard does not ask |
| The connector can limit one caller | The wizard says which before it asks, and the command names the next step for that caller |
| A name the account lacks | The MCP is created, and the agent's calls fail until the name is fixed with `airo mcp edit` |
| The cluster does not show the Connector | The MCP is created, and the command names `airo mcp list`, whose `CALLERS` says whether agents can use it |

**`CALLERS` says who can use an MCP.** People install it into Claude Code
and call as themselves. The project's agents call as the connector's app.
The connector says which of the two can use its service's MCP endpoint,
and which of them it can limit to resources.

| `CALLERS` | Meaning |
| --- | --- |
| `both` | People and agents, as for GitHub |
| `people` | The service takes only a person's own account, or the MCP has resources and the connector can limit only people. `airo agent create --mcp` and `airo agent mcp add` refuse the MCP, and the wizard shows it as not available |
| `agents` | The connector does not let people call as themselves, or the MCP has resources and the connector can limit only agents, as GitHub. `airo mcp install` and `airo mcp login` refuse it |
| `nobody` | The MCP names another tenant's Connection, or has resources on a connector that can limit no caller. `airo mcp describe NAME` shows its Connection and resources |

**The wizard of `create` offers the tools the Connection lists.** A
Connection whose service has an MCP endpoint lists the tools its app has
there (`status.mcp.tools`). The wizard asks whether to allow every tool. On
no, it shows them as a checklist, with a last row to write names instead.

```console
$ airo mcp create github-issues --connection acme-github
? Allow every tool of acme-github, which lists 2? (Y/n) › n
? Tools the MCP allows
  1. issue_read (Get information about a specific issue.)
  2. list_issues
  3. Write the names
```

| Case | What happens |
| --- | --- |
| The Connection lists no tools | The wizard asks for the names, and an empty answer allows every tool |
| `--tools` is given | The wizard asks nothing about tools |
| A name the Connection does not list | The MCP is created, and a line marked `!` names the tool. The list is what the connector's app has, and a person who installs the MCP may have other tools |
| A script without `--tools` | Every tool, as before |

| Column of `list` | Meaning |
| --- | --- |
| `TOOLS` | How many tools the MCP allows, or `all` |
| `CALLERS` | Who can use the MCP, as the table above explains. An MCP that the cluster has not answered for shows `both` |
| `READY` | `True` when its Ready condition is True and one of its callers can connect. People need the MCP's address. `airo mcp describe NAME` shows why not |
| `ACCOUNT` | `linked` or `not linked`: whether your account at the MCP's service is linked. `unknown` when the MCP is not ready or the identity provider did not answer, and `-` for an MCP people cannot use |
| `INSTALLED` | `yes` when airo added the MCP to Claude Code on this machine, for the current account and tenant |

**Linking is once for each person and service.** A second MCP of the same
service is already linked, and `airo mcp logout` removes the link for all
of them. The platform's identity provider keeps your token for the service.
It is not stored on your machine. During the link the browser returns to
`http://127.0.0.1:8976/callback`, so that port must be free.

**Claude Code gets no token to keep.** The entry that `airo mcp install`
adds holds the MCP's address and a command, `airo mcp headers`, which
Claude Code runs each time it connects. The command prints your current
access token as a header. It reads the token from airo's cache and asks the
identity provider only when the token is about to expire. It never opens a
browser: when the sign-in has ended, the MCP fails to connect until you run
`airo login`. The entry names the path of the `airo` that installed it, so
install again after moving the binary.

**A sign-in from before MCPs existed cannot fetch these tokens.** `airo mcp`
then says so: run `airo login` once more.

**The installed MCPs follow the active account and tenant.** `airo login`,
`airo account`, `airo tenant` and `airo logout` remove from Claude Code the
entries airo added for another account or tenant, and add those you
installed for the new one. Switching the project changes nothing. airo
changes only the entries it added, which it records in `airo/mcp.json` in
your configuration directory (`~/.config` on Linux, `~/Library/Application
Support` on macOS). An MCP server of your own under the same name stays,
and `airo mcp install` then asks you to remove it first.

**Without Claude Code on the machine, `airo mcp install` prints the
entry**, as JSON, for you to add to another agent that can run a command
for its headers. airo then records nothing and updates nothing on a switch.

## Supply credentials

Required capabilities: credentials

Run `airo credentialrequest list` in the selected tenant, then `airo credentialrequest setup acme-example`. Check the tenant and destination before filling in the requested fields. Passwords and keys stay hidden as you type or paste: each character shows as a star, so you can see that the value arrived and how long it is. Repeat the command to rotate the credentials.

For automation, pass `--from-stdin` and pipe a JSON object of field names and string values from your secret manager. The command replaces all requested fields together.

## Model providers

Required capabilities: agents, credentials

Run `airo provider create` to choose a type from the cluster’s Provider schema, then enter the key in the terminal or open the setup page. The command waits for model discovery. Choose Finish later or press Ctrl+C to keep the provider and resume with the command it prints. With redirected output, creation prints the next step without prompting. Pass `--wait` in a script to wait for readiness or `--wait=false` to skip the wait in the wizard. Set `--timeout` to change the five-minute wait.

For example, to create an OpenAI provider in tenant `acme` and resume setup later, run

```sh
airo provider create openai --type OpenAI
airo provider setup acme-openai
airo modelconfig list
```

Run `airo provider setup NAME` again to rotate the key. It also accepts `--from-stdin` with a JSON object containing `apiKey`. Use `airo provider list` for tenant accounts and `airo provider get NAME -o yaml` to see discovery status.

Choose `Anthropic`, `OpenAI` or `Typesafe` for a native account. For another service, use `--type OpenAICompatible --base-url https://example.com/v1`. The URL must include the API version path the service expects.

Define aliases with `--alias name=id`. Without `--model`, agent creation selects the only provider or prompts for one. It then uses that provider's default alias, selects its only model or asks which one to use. Scripts pass `--model` for ambiguous choices.

## Develop

```sh
go test -race ./...
go run ./cmd/airo tunnel 3000
```

[DESIGN.md](DESIGN.md) holds how commands are shaped, and
[AGENTS.md](AGENTS.md) the layout and the working rules.

**The workflow `CI` runs on every pull request and on `main`.**

| Job | Checks |
| --- | --- |
| `test` | `go mod tidy`, formatting, `go vet` and the tests |
| `vulnerabilities` | [govulncheck](https://go.dev/doc/security/vuln/): known vulnerabilities the code reaches, in the modules and in Go. Also every Monday, because advisories appear without a change here |
| `build` | Builds every release binary with GoReleaser, without publishing |

Dependabot opens pull requests for new versions of the Go modules and the
workflows' actions.

## Release

**A version tag releases the stable version; `main` is always installable
with Go.**

```sh
git tag v0.1.0 && git push origin v0.1.0
```

The workflow `Release` runs the tests and govulncheck, then
[GoReleaser](https://goreleaser.com): it puts the
binaries on the GitHub release and updates the cask in
[airohq/homebrew-tap](https://github.com/airohq/homebrew-tap). A tag with a
suffix, such as `v0.2.0-rc.1`, becomes a pre-release and leaves Homebrew as it
is. The workflow pushes the cask with the repository secret
`HOMEBREW_TAP_DEPLOY_KEY`, the private half of the deploy key `airo-cli
release` on the tap. To rotate it, add a new deploy key with write access
there, replace the secret, and delete the old key.

## License

[MIT](LICENSE)
