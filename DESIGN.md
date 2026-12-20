# Design

How `airo`'s commands are shaped, for people and coding agents adding or
changing one. `airo` may be the only tool a person has, so it covers both
daily tasks and managing resources, without kubectl.

## Grammar

**A resource command is `airo <noun> [verb] [argument]`**, like `gh issue list`.
The noun is a kind of resource. The docs and the help write it in the
singular, and the plural works too.

```sh
airo tunnel 3000             # the noun's default task
airo tunnel list             # a verb
airo tunnel delete my-app
airo chat "fix the build"    # a prompt for the default agent
```

| Part | Rule |
| --- | --- |
| Noun | A kind of resource, such as `tunnel` or `agent`. `tunnels` and `agents` mean the same |
| No verb | The noun's default task, if it has one. Otherwise the help |
| `list`, `get`, `describe`, `edit`, `delete` | Work for every kind the cluster serves, also kinds this binary does not know |
| `create` | Resource-specific flags. Agent, connection, trigger, mcp and tunnel also prompt for missing input on a terminal |
| Other verbs | Actions of one noun, such as `airo agent logs` |
| Inner noun | A part of a resource, such as `airo agent skill add SOURCE --agent NAME`. See below |
| No noun | Standalone actions such as `airo chat [PROMPT]`, `airo login`, `airo status`, `airo whoami`, `airo create -f`, `airo apply -f`, `airo version` |

**Every noun takes its plural.** `airo sessions list` is `airo session
list`, and `airo tunnels 3000` is `airo tunnel 3000`. A noun with its own
command names the plural as an alias, and a test fails when one does not. A
kind without a command takes the plural from the cluster. What is not a noun,
such as `airo login`, has one name.

**A noun that is not a kind in the cluster has only hand-written verbs.**
`airo session` is one: a session lives in the agents' API. It has `list`,
because people expect it, and no `get` or `delete`. Without a verb it prints
the help.
The root's help lists it under Chat Commands with `airo chat`, not under
Resource Commands, so it does not read as a kind.

**A noun that is the platform's word for a kind has its own verbs too.**
`airo project` is one: a project is a Namespace, and `airo namespace list`
still works for the kind. Its `list` and `get` use the same Namespace table.

**A part of a resource that people change by itself is a noun inside the
resource's noun**: `airo agent skill add SOURCE`. Such a part, like a skill
in an Agent, is not a kind in the cluster.

- **The resource is a flag named for the outer noun**, with its short form:
  `--agent` or `-a`. It has no default, because the command changes the
  resource: without the flag, airo asks on a terminal, even when the project
  has one, and fails elsewhere. It is never a second argument, because
  everything but the one argument is a flag.
- **Its verbs are `list`, `add` and `remove`**, not `create` and `delete`,
  because they change the outer resource and make or delete none. A verb of
  its own may follow, such as `upgrade`, which moves a pinned version to a
  newer one, as `gh extension upgrade` and `brew upgrade` do.
- **It takes its plural** like any noun: `airo agent skills list`.
- **It changes only the part it names.** The resource's other fields stay,
  also those this airo does not know.

**A noun gets a short form when people already know one**, as with familiar kubectl resource names.

- **Take the short form people use elsewhere**, such as kubectl's short
  names and `kubectx`. Do not invent one.
- **A kind's short names are its CRD's `shortNames`**, not airo's. kubectl,
  k9s and airo then share them, and a new one needs no new airo. A noun
  with its own command marks the kind it owns (`generic.Own`), and every
  name the cluster gives that kind runs the command: `airo ag list` is
  `airo agent list` once the Agent CRD names `ag`. The cluster is asked only
  for a first word that is no command, so other commands cost nothing.
- **People find short names where kubectl users look**: `airo
  api-resources`, and the `Aliases:` of the command's help, which asks the
  cluster quietly as a completion does. The root's help asks nothing.
- **Hard-code a short form only for what is no kind**, such as `ctx` for
  the hidden `airo context`.
- **A noun without a known short form has none.**
- **The README and the help use the long form**, and name the short one
  once.

**A noun's help groups its verbs as kubectl's help does.** The verbs every
kind has, `list`, `get`, `describe`, `edit` and `delete`, come first under
Basic Commands, also when the noun replaces one of them with its own, as
`airo project delete` does. The noun's own verbs follow in groups named
for what they are about, such as Agent Commands for `create`, `update`,
`skill` and `mcp`, and Local Run Commands for `serve` and `connect`. A group of one
verb is fine. A kind without a command of its own, such as `airo configmap
-h`, shows the same Basic Commands. A noun that is not a kind, such as
`airo session`, or an inner noun, such as `airo agent skill`, has no Basic
Commands and lists its verbs as one group. Add groups with
`ui.AddCommandGroup`, and the basic verbs with `generic.AddBasic`.

**`get` and `describe` show a resource as kubectl does, and `view` shows it
the way airo presents it.** `airo agent get` prints the Agent as the cluster
holds it. `airo session view` prints the conversation, and `airo tenant view`
the tenant's solutions and capabilities. A noun that has its own
presentation adds it as `view`.

## Default task

**A noun's default task is the one thing most people want from it**: `airo
tunnel 3000` serves a local port. A bare `airo agent` shows its resource commands.

- **Its argument is what the task acts on.** In `airo tunnel 3000 --name my-app`,
  the argument gives the port and the flag names the tunnel.
- **A noun whose task is to switch to one of its own is the exception.**
  `airo account NAME`, `airo tenant acme` and `airo project acme-web` select
  one, and `-` restores the previous one ([Arguments and flags](#arguments-and-flags)).
- **A verb wins over an argument.** `airo tenant list` lists tenants.
  A tenant named `list` is selected with `airo tenant -- list`.
- **Free-form prompts belong to `airo chat`.** `airo chat list` sends the
  word `list`. `airo agent list` lists agents, and an unknown agent verb
  returns an error.
- **A missing choice is resolved in the cluster, then by asking.** With no
  `--agent`, `airo chat` takes the project's only agent, then the one marked
  as default with the annotation `airohq.dev/default-agent: "true"`, then
  shows a picker. Where nobody can answer, such as in a script, it stops and
  lists the names. The agent creation wizard asks for the model
  before the harness unless the user names a harness or can skip the model.
  It excludes known API format mismatches, takes a sole matching harness
  and highlights the compatible default when several remain.
  Scripts use the only choice or the annotated default.
- **A default is an annotation on the resource, and the newest default
  wins.** Wherever a kind can be marked as the default, the mark is an
  annotation `airohq.dev/default-<noun>: "true"`, never a reserved name such
  as `default`. When several resources have it, the command takes the one
  created last, as Kubernetes does with the default StorageClass, and the
  name decides between two of the same second. It never stops because of
  two defaults. So a project's people override the platform's default by
  marking their own, and get it back by removing the mark. What the command
  creates refers to the resource by its real name, so a later change of the
  default moves nothing that exists.
- **Every picker is the same one**, from `internal/picker`. Choices appear inline
  below the question. Place the keyboard guide below the choices and any
  result count or empty-state message. Use Muted for this secondary help.
  Arrow keys move, typing filters, Enter chooses and Esc
  cancels. The selected name stays in the transcript. Plain terminals use
  numbered choices. Redirected commands take explicit arguments and flags.
- **A choice of several is a checklist**, `picker.Many`, with nothing
  checked at first. Space checks, Enter confirms, and Enter with nothing
  checked takes the row under the cursor. An answer of one's own, such as a
  custom filter, is the last row, and Enter on it asks for it. A list longer
  than the terminal shows the rows that fit around the cursor, and a line
  with their range, the total and the number checked. A row that cannot
  be chosen here stays in the list, muted and with the reason, so a person
  sees that it exists: it has no box, and no number on a plain terminal. Plain
  terminals take the numbers on one line, separated by commas.

## Arguments and flags

- **Everything but the one argument is a flag with a default that works**, so
  the shortest form does something useful.
- **A flag is named for what the person gets**, such as `--public` and
  `--no-auth`. The README names the field it sets.
- **People see account, tenant and project, never kubeconfig words.** An
  account is who signed in: a kubeconfig user, named after the token's
  email or what `airo login --name` gave, with the email as its tokens'
  session. A tenant is a context of that user, and a project is its namespace.
  Help, the README and output use only the three words, and never "user",
  which in a kubeconfig is the account. Who the cluster says the account
  is, is its username, as `kubectl auth whoami` prints it. kubectl's
  `--context`, `--cluster`, `--namespace` and `--user` keep working but are
  hidden, and `--user` and `--namespace` are `--account` and `--project`.
- **Name the working scope with `--account`, `--tenant` and `--project`.**
  Each overrides the saved choice for one invocation. The cluster decides
  access.
- **Switch persistently with `airo account NAME`, `airo tenant NAME` or
  `airo project NAME`.** Each switches one thing: `airo tenant` stays in the
  current account and never changes it implicitly. Each account remembers
  its last tenant, and each tenant its project.
- **The three switch alike.** Without a name each shows the picker, a name
  switches, `-` returns to the previous one, and every switch prints the
  same `Account:`, `Tenant:`, `Project:` block, or `Already in <kind> NAME`.
  `list` prints `CURRENT`, the name and what it holds, with `*` on the
  current one; a flag of the list, such as `-o`, prints the cluster's
  objects instead. A new noun that switches follows the same shape.
- **Tenants are the ones the account can read**, as kubectl lists what you
  may see: a member's own, or every tenant for a platform admin. Choosing a
  tenant gives the current account its own entry for it, even when another
  account has one.
- **A list keeps to the selected tenant.** All tenants of an account share
  one identity, so capsule-proxy answers with every tenant the account
  belongs to and cannot know the one the person chose. A list hides what
  belongs to another tenant and keeps what belongs to none: a namespaced
  object belongs to its project's tenant (`capsule.clastix.io/tenant` on the
  Namespace), and a cluster-scoped one to the tenant its label names
  (`airohq.dev/tenant`, the platform's rule for tenant-owned kinds). The
  rule names no kind, so a new tenant-owned kind needs no new airo. It
  filters the API's responses in `internal/generic`, so every output format
  shows the same objects. `-A`, `--all-projects`, lists every project of the
  tenant with a `PROJECT` column, and `-T`, `--all-tenants`, every tenant
  with a `TENANT` column. `get NAME`, `describe`, `edit` and `delete` act on
  the named object wherever it belongs: the filter is a view, and the
  cluster decides access.
- **`airo login` adds whoever confirms in the browser** and never replaces
  another account. It writes a context for each tenant the account belongs
  to and removes those it has left. With one tenant it selects it, with
  several it asks, and scripts pass `--tenant`. An account without tenants,
  such as a platform admin's, works without one.
- **Use `--name` when a flag names the command's own resource.** For example,
  `airo tunnel 3000 --name my-app` serves the tunnel named `my-app`.
- **When a flag refers to another resource by name, use the target resource's
  singular noun as the flag.** In `airo agent create --harness claude`,
  `--harness` selects the harness named `claude`. Use the same flag wherever
  another command refers to that resource.
- **A command that creates or changes resources takes `--dry-run`, and shows
  them with `-o yaml` or `-o json`,** as kubectl's `create`, `patch` and
  `set` do. People think of a command in terms of the resources it makes or
  changes, and a dry run shows them what it means in the Kubernetes API:
  most of all where one command makes several, as `airo agent create
  --local` does, or where a change lands in a field the person did not name,
  as `airo agent skill add` pins a skill in the Agent's spec. The flag is
  kubectl's and `airo create`'s: `--dry-run=server` sends each write with
  the API's dry run, so the cluster's defaults and admission checks show and
  a refusal is the one the real run would get. `--dry-run=client` builds the
  resources without sending them. A dry run reads what the command reads,
  such as the project's default harness or the Agent it changes, asks what
  it would ask, and writes nothing that persists. Without `-o` it says what
  it would do, a line per resource as kubectl prints it, such as
  `agent.api.kagent.dev/reviewer created (server dry run)`. With `-o yaml`
  or `-o json` it prints each resource as it would be after the command, in
  the order the command writes them: one object, or a `List` of several.
  `-o` without `--dry-run` is an error. A command that would then wait or
  hold a connection, such as `airo tunnel` or `airo agent serve`, stops
  after printing. `edit` has no dry run, as kubectl's has none: the editor
  shows the change before it is saved. A command builds its writes on the
  `internal/dryrun` client, so that one flag covers them all.
- **A create ends when the cluster has the resources**, as `kubectl
  create` does. It does not check references: a resource that refers to
  one that does not exist yet, such as a Connection before its Connector,
  is the cluster's to report in its status, and works once the other
  exists. The command reads the cluster only to offer choices, and waits
  for what it prints, such as a Connection's install link or a Tunnel's
  URL. `list`, `get` and `describe` show the rest.
- **`--wait` waits until the resources are ready**, on every command that
  creates or changes a kind with a Ready condition, with `--timeout`
  (default 5m). A command that starts what makes a resource ready has it
  too, such as `airo connection install`. Ready is the condition True for the resource's current
  generation, as `kubectl wait --for=condition=Ready` reads it, so one
  package, `internal/await`, serves every kind. A command waits for the
  resources of its own kind only, not for others it writes. A kind lists
  the Ready reasons that waiting does not change, which fail the wait at
  once, and those that wait for a person, such as an install. A script
  waits only with `--wait`, and a timeout fails it. A wizard waits unless
  `--wait=false`, with a spinner, and ends without an error at a reason
  that waits for a person, at the timeout or at Ctrl-C, saying why the
  resource is not ready. The resource stays whatever happens.
- **A command takes nothing the person did not choose** where a default
  would act in their name, such as the events an agent answers. A script
  names them, and the wizard asks with no as the default.
- **A dry run says where it differs from the real run**, in a note on
  standard error. A value only the cluster gives a resource once it exists,
  such as a Tunnel's URL, has a stand-in under the reserved `.invalid`
  domain. A resource that refers to another of the same dry run, as a
  RoleBinding refers to its Role, is one the server cannot check, because
  the other does not exist: it is shown as the command would send it.
- **Tab completes every name that exists**, as kubectl's completion does: an
  argument such as `NAME`, and a flag that names a resource, completes from a
  list in the selected tenant and project (`generic.Names`), which keeps to
  the tenant as `list` does. The
  kubeconfig's contexts and fixed choices complete without the network. A
  name for something new, as with `create NAME`, does not complete. A
  completion takes its scope from the kubeconfig and flags alone, caps each
  request at five seconds, and never starts a sign-in. When it fails, it
  offers nothing, and the command explains when it runs. What belongs to one
  agent, such as its skills or a session to resume, completes from the agent
  `--agent` names or the project's only one, and otherwise not at all. A
  name from another agent would not exist in the one named later. An empty
  completion makes the shell beep, which is the signal: airo prints none.
- **Tab offers files only where a path goes.** Cobra offers the directory's
  files for an argument or flag without a completion; airo offers nothing
  there, as kubectl does, so a new name or free text lists no files. A flag
  that takes a path is in `pathFlags` and completes files or directories;
  a test fails for any other argument or flag that would list files.
  kubectl's global flags keep cobra's default, as in kubectl.
- **The root's help lists no flags**, as kubectl's does: they are the flags
  of `airo KIND VERB`, which that verb's help shows. `airo options` lists the
  global flags.

## Capabilities and solutions

**A command behind a Tenant capability or solution says so before anything
else.** A tenant turns on features with the labels
`capabilities.airohq.dev/<name>` and `solutions.airohq.dev/<name>`, which
`airo tenant` lists. A command, or a flag such as `airo agent create
--local`, that only works with some of them names all of them:

- **The help starts with them.** The long help opens with
  `Required capabilities: agents, tunnels, local-agents`, then
  `Required solutions: adlc` when there are any, each list in the order the
  feature builds on them, followed by an empty line. A flag that adds a
  requirement names it in its own description, such as `(required
  capabilities: local-agents)`.
- **The README names them** in the command's section, in the same words.
- **The cluster decides, and the command does not check the labels.** The
  platform enforces a capability with the grants and policies it gives the
  tenant, so kubectl and other clients meet the same limits. Which labels
  grant which permissions is the platform's to change, so the CLI never
  reads the Tenant's labels to allow or refuse anything. The command sends
  its requests, and the cluster refuses what the project may not do.
- **The command explains a refusal with the same names.** A Forbidden on a
  resource the feature needs becomes an error that names the project and the
  required capabilities or solutions, as the help does, tells the person to
  ask a tenant administrator, and keeps the cluster's own message: `project
  acme-web does not allow local agents: ask a tenant administrator to enable
  the local-agents capability: <the cluster's error>`. The person's own
  permissions can cause the same refusal, and the cluster's message shows
  which.
- **A command may ask before it acts.** Where a refusal halfway would leave
  work to undo, the command may ask the cluster with a SelfSubjectAccessReview
  whether it may create the resources it is about to create, as `kubectl auth
  can-i` does, and explain a "no" in the same way. It asks about its own
  requests, never about labels.
- **A command that fails halfway removes what it created**, as in
  [Cleanup](#cleanup).

**Basic commands that work for every tenant say nothing about
capabilities.** `airo login`, `airo project`, `list`, `get` and the other
verbs every kind has need no line in the help, and their refusals need no
explanation beyond the cluster's.

## Output

**Output starts with what the person needs next**, such as the URL.

**What a task produces goes to standard output, and notes about it to
standard error.** An agent's answer can be piped, and the session's ID does
not end up in it.

**An ID a command prints is one another command takes as it is.** The
session ID of `airo chat` and `airo session list` goes into `airo session
view`, `airo session cancel` and `airo chat -r`.

## Terminal

How `airo` looks and behaves when a person sits at it. The models are `gh`
for commands that print and end, and Claude Code and Codex for a
conversation.

**A person at a terminal gets style, and everything else gets plain text.**
A stream is styled only when it is a terminal, and never when `NO_COLOR` is
set or `TERM` is `dumb`. A pipe, a file and a script get the same words
without colour, symbols that move, or escape codes.

**Style never changes the words, and never carries meaning alone.** A colour
comes with a word or a symbol that says the same, so the output reads the
same in a pipe, in a log and to someone who does not see the colour. The
backticks that mark a command ([Commands, results and
errors](#commands-results-and-errors)) are a mark, not words: a terminal
shows the Command role in their place, as Markdown does for inline code.

**A command is interactive only when both its input and its output are
terminals.** Everything a person can choose in a picker or a prompt is also
a flag. Where nobody can answer, the command stops and names the choices.

**Creation prompts start with the resource and current project.** Mark each
question with `?` in the chat prompt's Accent style. Ask only for missing
input and keep questions on standard error. A manifest supplied to
`airo create -f` goes directly through kubectl's generic creation path.

**A command stays in the scrollback.** No full-screen mode. A conversation
keeps a live region at the bottom, for the input and the status, and what
was said scrolls up as ordinary text. On exit the live region is gone, and
what the person needs next, such as how to resume, is the last thing
printed.

**Colours are named for what they mean, in one place.** `internal/ui` holds
them, and a command writes no escape code of its own.

**Keep the UI accent separate from Markdown.** Use Codex's quiet hierarchy
and adaptation to the terminal as the reference. Keep the current prompt
accent for small UI details: the `›` marker, focus and the current choice.
Do not carry that colour through every heading, link and code token. Markdown
has its own theme, described below. Prose and commands stay prominent through
readable text, spacing and weight. Use warm, muted amber for UI warnings.

| Role | Tone | Used for |
| --- | --- | --- |
| Default | The terminal's own foreground and background | Answer prose, prompts, a command on its own line and other ordinary text |
| Command | Bold, in the terminal's foreground | A command, flag or value the person types, marked inside a sentence |
| Muted | A readable secondary neutral | Supporting IDs, the words that lead to a command, keys, timestamps and the agent's `•` marker |
| Accent | The existing prompt accent | The prompt's `›` marker, a focused control or the selected item's label |
| AgentName, HarnessName, ModelName | Lavender, soft green and warm yellow, respectively | The three bold values in the chat status line |
| Success | The terminal's green | A completed outcome, with `✓` or a word such as `Done` |
| Warning | Warm, muted amber | Something needing attention, with `!` and an explanation |
| Error | The terminal's red | A failure, with `✗` or `Error` and what went wrong |

**Adapt the shades to the terminal.** Codex's [semantic styles][codex-colours]
and [contrast handling][codex-contrast], pinned to CLI 0.169.0, are references
for the approach. The UI shades below retain the current prompt accent and
attention colour. They do not define the Markdown theme. Use them as starting
points on terminals that support RGB colours, then adjust for the actual
background:

| Tone | Dark background | Light background |
| --- | --- | --- |
| Accent | `#6BB8C4` | `#226D7A` |
| Warning | `#C6A46A` | `#826021` |
| AgentName | `#B4BEFE` | `#7287FD` |
| HarnessName | `#A6E3A1` | `#40A02B` |
| ModelName | `#F9E2AF` | `#DF8E1D` |
| Muted text | Blend about 60% of the terminal foreground with 40% of its background, then adjust for readability | The same rule, using the light theme's colours |

- **Inherit the canvas.** Do not impose a black background or white text.
  Optional input and selection fills should be subtle. For a neutral input
  fill, start with 12% white over a dark background or 4% black over a light
  one. Leave ordinary transcript text on the terminal's background.
- **Readability wins over an exact hex value.** When the background is known,
  aim for at least 4.5:1 contrast for informative text, including muted hints
  and coloured labels. Check the foreground against a selection's actual
  fill too. Faint decorative rules may have less contrast; essential text
  may not. Do not rely on the terminal's dim attribute to make text readable.
- **Fall back by capability.** RGB terminals can use the preferred tones;
  256-colour terminals use the nearest readable palette entry. On a terminal
  with only 16 colours, prefer its cyan for the accent when readable, and
  keep semantic green and red for outcomes. Use the default foreground with
  bold or underline wherever a palette colour lacks contrast. If the
  background cannot be determined, omit custom fills and favour the default
  foreground. Never assume ANSI colour 8 is readable grey on every theme,
  or yellow is readable on white. Colour detection must not delay startup
  or consume the person's input.
- **Use UI colour for UI meaning.** Keep the main accent on small controls.
  Colour a status marker or short label, leaving its explanation in Default.
  Markdown colours describe document structure and syntax; they do not reuse
  the UI's success, warning or error roles. Keep selection, warnings and
  failures distinguishable through words, markers or emphasis when colour is
  disabled.
- **Review both themes and fallbacks.** Preview dark and light terminals,
  16- and 256-colour output, `NO_COLOR`, `TERM=dumb`, and redirected output.
  A quiet appearance must still be easy to read.

[codex-colours]: https://github.com/openai/codex/blob/rust-v0.169.0/codex-rs/tui/src/style.rs
[codex-contrast]: https://github.com/openai/codex/blob/rust-v0.169.0/codex-rs/tui/src/style/contrast.rs

**Waiting is shown.** What takes longer than a moment shows a spinner on
standard error, with what it waits for and for how long. It leaves no trace
when it ends.

**A status line says what happens, never which keys to press.** Spinners,
progress, working and idle status lines carry the state, the subject and
the elapsed time. Keys that work everywhere, such as Ctrl-C to stop, are
not repeated there. Key help has three places only:

| Where | What |
| --- | --- |
| A picker's guide | One Muted line below its choices ([Default task](#default-task)), because the keys of a list are not obvious |
| A contextual hint | Once, after an action whose result needs explaining, such as the first Ctrl-C in a chat or Enter during a turn |
| Help | `/help` in a chat, and a command's `--help`. A chat on a plain terminal, which has no `/help`, says once as it starts how to leave |

A question may name its answer, such as `(Enter to skip)` or `(y/N)`,
since that tells what the answer means, not a key guide.

**An agent's text is rendered as markdown on a terminal, and is the agent's
own text in a pipe.**

**Markdown has its own theme.** Use Catppuccin Mocha on dark terminals and
Catppuccin Latte on light terminals, the default theme family used by Codex's
[Markdown renderer][codex-markdown] and [syntax highlighting][codex-syntax].
Follow [Catppuccin's markup scopes][catppuccin-markup] for document colours and
use the bundled Catppuccin syntax styles for code. Do not recolour the whole
theme with Airo's UI accent.

| Markdown element | Treatment |
| --- | --- |
| Headings | Rose for H1, peach for H2, yellow for the remaining levels; H1 is bold and underlined, H2 bold, H3 bold and italic, H4–H6 italic |
| Strong and emphasis | Rose, with bold and italic respectively |
| Inline code | Green, without the Markdown delimiter backticks |
| Links | Blue and underlined |
| Quotes and list markers | Pink quotes, teal bullet markers and blue numbered markers; ordinary list text stays neutral |
| Fenced code | The full syntax theme: distinct keyword, type, function, string and number colours, with readable muted comments |
| Tables | Bold yellow headers, a heavy horizontal header rule and light muted rules between body rows; no vertical borders |

Preserve these hues where readable, adjusting for the actual terminal
background and colour capability. Prose inherits the terminal foreground;
all content inherits its background, including diff tokens inside code.
Use the same theme for live answers and replayed history. Unknown terminal
colours fall back to readable neutral Markdown; pipes retain the original
Markdown source.

List markers include their punctuation in the marker colour. Preserve an
ordered list's starting number and align wrapped lines under its text.
Nest lists four columns beyond the parent's marker; keep blank lines in
loose lists and between paragraphs inside an item.

Give table cells one column of padding on each side and leave two columns
between cells. Size columns to their contents, wrap long prose, and respect
left, centre and right alignment. On narrow terminals, show labelled records
when columns cannot fit without splitting words. Keep inline formatting and
links inside cells; never truncate cell contents.

[codex-markdown]: https://github.com/openai/codex/blob/rust-v0.169.0/codex-rs/tui/src/markdown_render.rs
[codex-syntax]: https://github.com/openai/codex/blob/rust-v0.169.0/codex-rs/tui/src/render/highlight.rs
[catppuccin-markup]: https://github.com/catppuccin/bat/tree/main/themes

**Messages have space to breathe in the styled chat.** Leave one blank line
between messages, and between the conversation and the live input or status.
The person's message starts with bold `› ` in Accent, using the same
U+203A character as [Codex's prompt][codex-prompt]; the agent's starts with
`• ` in Muted. Use the same marker in the editable prompt. Reserve those two
columns on every continuation line, so wrapped prose and multiline prompts
align with the first character after the marker. Markdown lists, quotes,
tables and code keep their own
indentation inside that margin. Show a marker once per message, never once
per streamed chunk or paragraph. Live answers and restored history use the
same layout. Pipes keep the agent's original text without these markers.

```text
› Explain the failure and suggest
  what to try next.

• The build fails during lint.
  Remove the unused import and rerun it.

› Can you fix it?
```

**The agent's steps show between its messages, quieter than its words.** As
in Codex, a tool call is one Muted line on standard error with the `•`
marker: `Ran` and the command for a shell, or `Used` and the tool's name
with its main argument. A result that worked adds nothing; a failed one is a
line with `✗` in Error. A tool call ends the message before it, and the text
after it is a new message with its own marker. The agents' API marks only
tool activity: it does not tell a preamble from the answer, nor carry the
model's reasoning, so `airo` shows neither as such.

[codex-prompt]: https://github.com/openai/codex/blob/rust-v0.169.0/codex-rs/tui/src/bottom_pane/chat_composer.rs#L4895

**Resuming an interactive conversation restores what was said.** Both
`--resume` and `--continue` load saved prompts and answers, oldest first,
before accepting the next prompt. Use the same formatting as live chat,
and include earlier prompts in Up/Down history. Keep a draft typed during
loading, without sending it automatically. Plain terminal conversations
replay history too. A single prompt, supplied as an argument or on stdin,
prints only its new answer. Loading history is a snapshot, not a connection
to an already-running turn's stream; label saved unfinished states clearly.

**The status line identifies the conversation.** Under the input, show the
agent's name, configured harness and model on the left, without `Agent`,
`Harness` or `Model` prefixes. Separate them with muted middle dots. Use
bold lavender for the agent, soft green for the harness and warm yellow for
the model, taking the tone from Codex's status line. Keep the session ID
muted. Adapt these colours to the background and fall back to neutral bold
when colours are unknown or limited. Resolve the model's actual name from
its ModelConfig, including referenced templates;
do not present a configuration alias as the model. Load these details without
blocking input, and mark unavailable fields as unknown. These are the Agent's
current settings, not a claim about a resumed session's pinned revision.
On the right, show the full session ID as soon as it is known, including
immediately on resume. Keep it easy to select and copy. If the row is too
wide, move the ID to a separate right-aligned line; never abbreviate it.
Keep the working status and elapsed time above the input while a turn runs.

**Keys mean what people know from other tools.** Keep routine keyboard help
behind `/help`, with contextual hints after an action needs explanation,
such as Enter during a turn or the first Ctrl-C. Do not repeat the key guide
in the idle or working status line, or in the wait before a chat starts
([a status line says what happens](#terminal)).

| Key | Does |
| --- | --- |
| Enter | Sends |
| Shift-Enter, Ctrl-J | A new line in the prompt. Ctrl-J works where the terminal does not tell Shift-Enter from Enter |
| Ctrl-V | Pastes files, an image or text into the draft |
| Ctrl-F | Attaches a typed or dropped file path on the last line |
| Backspace | Removes the last attachment when the input is empty |
| Up, Down | The earlier prompts, without reattaching files |
| Esc | Stops what runs now, such as the agent's turn |
| Ctrl-C | Clears the prompt. On an empty prompt, or while something runs, it asks for a second Ctrl-C |
| Ctrl-C twice | Leaves. What outlives the terminal goes on ([Cleanup](#cleanup)) |
| Ctrl-D | Ends the input, on an empty prompt |

**Leaving never stops work by surprise.** People press Ctrl-C to stop an
agent, as in other agent CLIs. While a turn runs, the first Ctrl-C says what
each key does, such as "Esc stops the agent · Ctrl-C again leaves, the agent
works on", and only a second one leaves.

**The next prompt can be drafted while a turn runs.** The input stays
editable, and Enter keeps the draft with a hint to send it after the turn
ends. Finishing or stopping a turn never sends the draft automatically.
History keeps sent prompts and restores the unfinished draft on returning
past the newest one.

**Slash commands are explicit local shortcuts in the interactive chat.**
Only the whole prompts `/help` and `/exit` are reserved: they show help and
leave the conversation. Other slash-prefixed prompts go to the agent
unchanged. Arguments and piped input are always prompts, so
`airo chat /help` sends the literal text. A slash command never adds a
second way to manage platform resources; those remain CLI commands.

**A resource looks as kubectl prints it.** `list` and `get` without a name
show the collection. `get NAME` shows one object. Both verbs keep the
cluster's table: its columns, their order and their upper-case headers. On a
terminal, style may mute the header and colour a status word, and adds or
removes nothing.

- **`-o yaml` and `-o json` are data, and are never styled**, also on a
  terminal.
- **A name or an ID is never cut**, because the person copies it into the
  next command. A table that is too wide cuts free text, such as a
  description, and only on a terminal.

**Text fits the terminal's width.** Prose wraps at words, and everything
works at 80 columns.

**One library family draws everything**: Charm's Bubble Tea, Bubbles, Lip
Gloss and Glamour. No second one for pickers, prompts or colour.

### Commands, results and errors

A command that `airo` tells the person to run must not read as one more
phrase of the sentence around it. `internal/ui` holds the helpers below, so
a command writes neither the marks nor their style itself.

**A command the person runs next stands on its own line.** When output ends
with something to do, such as seeing why a resource is not ready, switching
tenants or resuming a session, say why in one short line in Muted, ending
with a colon, and put the command alone on the next line in Default. That
line has no indentation, label, prompt mark, backticks or trailing
explanation, so the whole line can be copied. It comes last. A placeholder
the person fills in is in capitals, such as `NAME`. `ui.Next` writes it.

```text
Created connection acme-slack in tenant acme
  connector: slack
  ! not ready: open the install link
It works once it is ready. See why with:
airo connection describe acme-slack
```

**A command inside a sentence is marked.** An error, or a line that cannot
end in a command, wraps what the person types in backticks: a command, a
flag with its value, or a value such as `NAME=SOURCE`. Plain output keeps
the backticks, as `cargo` and `rustc` print them. On a terminal the Command
role takes their place. Resource names and IDs are not marked, unless they
are part of a command. `ui.Code` marks, and `Styles.Message` renders.

```text
Error: connection acme-slack exists: pick another name, or delete it with `airo connection delete acme-slack`
```

**Muted is for the words around a command, never for the command.** A
Muted line, such as a wizard's note, holds no command.

**A result line has a marker, and the colour comes with it.** `✓` in
Success for a result that worked, `!` in Warning for one that needs the
person, `✗` in Error for one that failed. The text after the marker stays
in Default. The marker is there in plain output too.

```text
  ✓ ready
  ! not ready: the Slack app is not installed
```

**Every command shows an error the same way**: once, on standard error,
`Error:` in the Error role, then what went wrong, then how to fix it, with
its commands marked. `ui.PrintError` writes it; a command returns its error
and lets `airo` print it.

**Help keeps cobra's layout.** Its examples show commands on lines of their
own, and its prose names commands as words.

### Closing messages

**The closing message tells the person how to return.** Take the concrete
resume command from [Codex's exit summary][codex-exit] and
[Claude Code's resume hint on exit][claude-exit] as the model. The rules
below are airo's: a short, useful ending that leaves the answer prominent.

**Print it once when the command exits, after removing the live region.**
Completing a turn in an open conversation returns to the input. The agent's
answer stays on standard output; the CLI's closing message goes to standard
error. Do not add another summary of the answer, a success banner, or usage
statistics by default.
Leaving an empty conversation that created no session needs no closing hint.

| What happened | What the closing message needs |
| --- | --- |
| A single prompt finished, or the person left an idle conversation | Just the resume hint |
| The person detached from a running turn | Say the agent works on in the cluster, then give the resume command |
| The turn was canceled or failed | Keep the cancellation or failure reason visible; give the resume command if the session is known. Do not imply work continues |
| The connection failed before the turn's result arrived | Say the result is unknown and work may still be running; give the resume command if known |
| A prompt was sent but no session ID arrived | Say why there is no resume hint; do not invent an ID or fall back to `--continue`, which could select another session |

**Separate the closing message from the answer with a blank line.** Keep
any status to one short sentence. Then print `Resume this session with:`
and the command, as [a command the person runs
next](#commands-results-and-errors) stands. No border or decorative
separator is needed.

**Give one command that names this session.** Use the full agent name and
session ID, without truncation or placeholders. The ID appears once, in the
command; a separate `Session ID` line adds nothing. Put the command last so
it is easy to find and copy. Its line contains only the command: no
indentation, label, prompt mark, backticks or trailing explanation. Use this
format for session commands' resume hints too. An error already shown needs
no second copy.

An ordinary exit:

```text
The build fails in the step lint: main.go has an unused import.

Resume this session with:
airo chat -a reviewer -r 7c9e6679-7425-40de-944b-e07fc1f90ae7
```

Detaching from work that is still running:

```text
I am checking the build logs.

Detached. The agent works on in the cluster.
Resume this session with:
airo chat -a reviewer -r 7c9e6679-7425-40de-944b-e07fc1f90ae7
```

[codex-exit]: https://github.com/openai/codex/blob/main/codex-rs/tui/src/app/exit_summary.rs
[claude-exit]: https://github.com/anthropics/claude-code/blob/main/CHANGELOG.md#2131

## Cleanup

**A command removes what exists only for its task, and the cluster removes
it when the command cannot.**

| Resource | On exit | Cleanup after interruption |
| --- | --- | --- |
| Durable Agent created by `airo agent create --local` | Ctrl-C in `airo agent connect NAME` disconnects the machine. The Agent stays available for reconnection | Deleting the Agent garbage-collects its dedicated relay resources |
| Temporary Agent created by `airo agent serve`, including with `--name` | The command deletes the Agent | The janitor deletes the expired Agent. Kubernetes garbage-collects its dedicated relay resources whenever the Agent is deleted |
| Codex or Claude subscription login | The container sandbox prepares credentials before `serve` creates an Agent or `connect` starts serving. The engine keeps them for later workers. | The user can remove the provider’s credential volume printed at sign-in |
| Host directory shared with `--workspace` | Edits remain on the host | Owned by the user |
| Temporary volume of `airo agent serve` | Remove the volume after the supervisor stops | The next serving process in the same project and engine can reclaim an abandoned volume after its Agent disappears |
| Created for the task, such as the Tunnel of `airo tunnel 3000` | The command deletes it | The cluster deletes it soon after the command is gone, also when the process was killed |
| Outlives the terminal, such as an agent's session | Ctrl-C detaches, the work goes on | Its own system archives it after a longer time |
| Existed before the command | Left as it is | None |

**Never rely on the command's exit for cleanup.** A resource a command
creates for a task has an owner or an expiry in the cluster from the moment
it is created.

## APIs

**Resources go through the Kubernetes API.** What is not a resource, such as
an agent's sessions and chat, may use the component's own API on two
conditions:

- **The address comes from the cluster**, such as a resource's status or a
  ConfigMap in the project, not from a flag or a built-in URL. An address
  that is not `https` is refused, because the call carries the person's
  token.
- **The caller is the person signed in with `airo login`.** No self-declared
  identity.

**A token for another API comes from the same sign-in.** An API that takes
an access token of its own, such as an MCP's address, names the audience in
the cluster, in the resource's status. `airo` fetches that token with the
sign-in's refresh token at the issuer the kubeconfig names, and caches it
next to the sign-in's other tokens until shortly before it expires. The
refresh token rotates and kubectl's credential plugin shares it, so every
refresh holds the cache's lock: one process refreshes and the others read
what it saved. A token is never printed, logged or put in a URL. The one
command that prints one, `airo mcp headers`, is the helper another program
runs for exactly that, and is hidden.

**One package knows the identity provider.** Linking a person's account at
an external service is the identity provider's own API, not the cluster's.
`internal/myaccount` speaks Auth0's My Account API, and holds the one
address `airo` derives instead of reading: the issuer's with `me/` added.
Nothing else in `airo` may depend on which identity provider the platform
uses. Another provider gets another package like it.

**A helper another program runs never asks a person.** `airo mcp headers`,
like `airo credential` in a completion, opens no browser and prompts for
nothing: it prints its answer on standard output and nothing else, or fails
with one line on standard error.

**`airo` changes another program's configuration only through that program,
and only what it added.** `airo mcp install` adds an MCP server to Claude
Code with `claude mcp add-json`, and records it in `airo/mcp.json` in the
user's configuration directory. Every later change, such as the switch of
an account or a tenant, touches only the entries recorded there. An entry
the person made stays, also under the same name.

**Public services outside the platform may have a built-in address** when
the call carries no credentials and holds nothing of the project. Pinning a
skill reads its Git host or registry, and `airo agent skill search` asks a
public directory of skills such as skills.sh. Such a call sends only what
the person typed, such as a source or search words, and an answer from it
is data: text shown on the terminal is stripped of control characters.
