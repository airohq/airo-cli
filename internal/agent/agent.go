// Package agent implements airo agent for managing agents and airo chat
// for conversations with them.
package agent

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/cli-runtime/pkg/genericclioptions"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/airohq/airo-cli/internal/await"
	"github.com/airohq/airo-cli/internal/choice"
	"github.com/airohq/airo-cli/internal/dryrun"
	"github.com/airohq/airo-cli/internal/generic"
	"github.com/airohq/airo-cli/internal/mcp"
	"github.com/airohq/airo-cli/internal/skill"
	"github.com/airohq/airo-cli/internal/ui"
	"github.com/airohq/airo-cli/internal/wizard"
)

// The kinds behind airo agent, named only here: Airo-owned kinds are planned
// to replace them. The CLI reads them as unstructured and uses only the
// fields it needs, so it depends on the cluster's API and on no component's
// Go types.
var (
	agentGVK       = schema.GroupVersionKind{Group: "api.kagent.dev", Version: "v1alpha3", Kind: "Agent"}
	harnessGVK     = schema.GroupVersionKind{Group: "api.kagent.dev", Version: "v1alpha3", Kind: "Harness"}
	modelConfigGVK = schema.GroupVersionKind{Group: "api.kagent.dev", Version: "v1alpha3", Kind: "ModelConfig"}
	templateGVK    = schema.GroupVersionKind{Group: "api.kagent.dev", Version: "v1alpha3", Kind: "AgentTemplate"}
)

// The runtimes a Harness can select, as the fields of its spec. A Harness
// with byo runs its own image, which may need no model from the Agent.
var runtimes = []string{"claude", "codex", "kagent", "byo"}

const runtimeBYO = "byo"

// How long airo agent skill waits for the Agent to be ready. The cluster builds the
// Agent's runtime first, which takes longer than a Tunnel's URLs.
const readyTimeout = 3 * time.Minute

// The Tenant capabilities the agent commands need
// (DESIGN.md#capabilities-and-solutions).
var (
	needsAgents      = ui.Requirements{Capabilities: []string{"agents"}}
	needsLocalAgents = ui.Requirements{Capabilities: []string{"agents", "tunnels", "local-agents"}}
	// --local adds these to agent create.
	needsLocalRelay = ui.Requirements{Capabilities: []string{"tunnels", "local-agents"}}
)

// NewCommand returns the agent resource commands.
func NewCommand(flags *genericclioptions.ConfigFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "agent",
		Aliases: []string{"agents"},
		Short:   "Manage agents in the current project",
		Long:    "Create, list, inspect, update, edit or delete agents in the current project. Use airo chat to start a conversation.",
		Example: `  airo agent list
  airo agent get assistant
  airo agent create reviewer --prompt "You review pull requests."`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			return fmt.Errorf("unknown agent verb %q: see `airo agent --help` for verbs, or use `airo chat` to send a prompt", args[0])
		},
	}
	create, update := newCreateCommand(flags), newUpdateCommand(flags)
	serve, connect := newServeCommand(flags), newConnectCommand(flags)
	ui.Require(needsAgents, cmd, create, update)
	ui.Require(needsLocalAgents, serve, connect)
	generic.Own(cmd, agentGVK.GroupKind())
	generic.AddBasic(cmd, generic.Commands(flags, cmd.Name())...)
	ui.AddCommandGroup(cmd, "agent", "Agent Commands", create, update, newSkillCommand(flags), newMCPCommand(flags))
	ui.AddCommandGroup(cmd, "local", "Local Run Commands", serve, connect)
	return cmd
}

// options are the flags of agent create.
type options struct {
	prompt      string
	promptFile  string
	description string
	model       string
	harness     string
	local       bool
	skills      []string
	mcps        []string
}

func newCreateCommand(flags *genericclioptions.ConfigFlags) *cobra.Command {
	var o options
	var dry *dryrun.Options
	var wait *await.Options
	cmd := &cobra.Command{
		Use:   "create [NAME]",
		Short: "Create an agent from a prompt",
		Long: `Create makes an Agent in the project. The wizard then waits until it
is ready, and a script with --wait; airo chat waits for it too.

By default the agent uses an existing project Harness. The wizard offers
the project's Harness and model choices and highlights the defaults. Use
--harness or --model to supply a choice directly.
Use --local for a durable Agent served from your machine. The CLI creates
its private relay in the same project. Connect or reconnect with airo agent connect NAME.
In scripts, give NAME and --prompt or --prompt-file.
A script uses the project's only choice or its default when a flag is omitted.

--skill adds a skill, and may be repeated. airo pins a branch or a tag to
its commit, and an image tag to its digest, because the Agent holds only
immutable versions. Change the skills later with airo agent skill.

--mcp gives the agent the tools of an MCP of the project, and may be
repeated. The agent calls them as the connector's app, such as a GitHub
App, not as a person. airo mcp list shows the project's MCPs. Change the
MCPs later with airo agent edit NAME.

Other tools and the other fields of an Agent go in a file, for
airo apply -f.`,
		Example: `  airo agent create reviewer --prompt "You review pull requests."
  airo agent create laptop --local --prompt "You are a coding assistant."
  airo agent create reviewer --prompt-file prompt.md --model sonnet-5.5 --harness claude
  airo agent create reviewer --prompt-file prompt.md \
    --skill https://github.com/anthropics/skills/tree/main/skills/pdf
  airo agent create triager --prompt "You triage issues." --mcp github-issues`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ns, _, err := flags.ToRawKubeConfigLoader().Namespace()
			if err != nil {
				return err
			}
			var w *wizard.Wizard
			if o.promptFile != "-" {
				w = wizard.New(cmd, "agent", ns)
			}
			name, err := w.Name(args)
			if err != nil {
				return err
			}
			if w == nil && o.promptFile == "" && strings.TrimSpace(o.prompt) == "" {
				return fmt.Errorf("provide instructions with `--prompt` or `--prompt-file`")
			}
			// A source airo cannot read fails before anything is asked or sent.
			for _, arg := range o.skills {
				if _, err := skill.Parse(arg); err != nil {
					return err
				}
			}
			if _, err := mcpNames(o.mcps); err != nil {
				return err
			}
			cfg, err := flags.ToRESTConfig()
			if err != nil {
				return err
			}
			c, err := client.New(cfg, client.Options{})
			if err != nil {
				return err
			}
			if o.promptFile != "" {
				if o.prompt, err = readPrompt(cmd.InOrStdin(), o.promptFile); err != nil {
					return err
				}
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return create(ctx, cmd.OutOrStdout(), dry.Client(c), ns, name, o, w, wait)
		},
	}
	cmd.Flags().StringVar(&o.prompt, "prompt", "", "the agent's system prompt")
	cmd.Flags().StringVar(&o.promptFile, "prompt-file", "", "a file with the agent's system prompt, or - for standard input")
	cmd.Flags().StringVar(&o.description, "description", "", "what the agent is for, in a line")
	cmd.Flags().StringVar(&o.model, "model", "", "name of the ModelConfig to use (default: the project's only one, or its default)")
	cmd.Flags().StringVar(&o.harness, "harness", "", "name of the Harness to run on (default: the project's only one, or its default)")
	cmd.Flags().BoolVar(&o.local, "local", false, needsLocalRelay.Flag("create a durable Agent with a dedicated relay for airo agent connect"))
	cmd.MarkFlagsMutuallyExclusive("local", "harness")
	cmd.MarkFlagsMutuallyExclusive("prompt", "prompt-file")
	cmd.Flags().StringArrayVar(&o.skills, "skill", nil, "a skill's source, such as https://github.com/OWNER/REPO/tree/main/PATH; repeat for more")
	cmd.Flags().StringArrayVar(&o.mcps, "mcp", nil, needsMCPs.Flag("an MCP of the project whose tools the agent may use, as the connector's app; repeat for more"))
	generic.CompleteFlag(cmd, "mcp", mcp.Complete(flags))
	completeAgentRefs(cmd, flags)
	dry = dryrun.AddFlags(cmd)
	wait = await.AddFlags(cmd)
	return cmd
}

// readPrompt reads the system prompt from a file, or from in for "-".
func readPrompt(in io.Reader, path string) (string, error) {
	var (
		data []byte
		err  error
	)
	if path == "-" {
		data, err = io.ReadAll(in)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return "", fmt.Errorf("read the prompt: %w", err)
	}
	if strings.TrimSpace(string(data)) == "" {
		return "", fmt.Errorf("the prompt in %s is empty", path)
	}
	return string(data), nil
}

// create resolves the flags against the project, creates the Agent and
// waits until it is ready as wait says.
func create(ctx context.Context, out io.Writer, c client.Client, ns, name string, o options, w *wizard.Wizard, wait *await.Options) error {
	// An MCP the project lacks fails before anything is asked.
	mcps, err := namedMCPs(ctx, c, ns, o.mcps)
	if err != nil {
		return err
	}
	if w != nil && strings.TrimSpace(o.prompt) == "" {
		var err error
		if o.prompt, err = w.Required("Instructions"); err != nil {
			return err
		}
	}
	skills, err := pinSkills(ctx, o.skills)
	if err != nil {
		return err
	}
	if w != nil && len(o.skills) == 0 {
		if skills, err = askSkills(ctx, w); err != nil {
			return err
		}
	}

	var substrate map[string]any
	harnessRuntime := runtimeBYO
	if o.local {
		if problems := validation.IsDNS1123Label(name); len(problems) != 0 {
			return fmt.Errorf("a local Agent shares its Tunnel name, which must be a DNS label: %s", strings.Join(problems, ", "))
		}
		substrate, err = localSubstrate(ctx, c, ns)
		if err != nil {
			return err
		}
		o.harness = name
		if o.model != "" {
			if _, err := choose(ctx, c, ns, models, o.model, nil); err != nil {
				return err
			}
		}
	} else {
		h, model, err := chooseRuntime(ctx, c, ns, o.harness, o.model, w)
		if err != nil {
			return err
		}
		o.harness, harnessRuntime, o.model = h.GetName(), runtime(h), model
	}
	if w != nil && len(o.mcps) == 0 {
		if mcps, err = askMCPs(ctx, w, c, ns); err != nil {
			return err
		}
	}

	a := build(ns, name, o)
	if err := setSkills(a, skills); err != nil {
		return err
	}
	if err := setMCPs(a, mcps); err != nil {
		return err
	}
	if err := c.Create(ctx, a); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("agent %s/%s exists: pick another name, or delete it with `airo agent delete %s`", ns, name, name)
		}
		return fmt.Errorf("create agent %s/%s: %w", ns, name, err)
	}
	if o.local {
		if err := provisionLocalRelay(ctx, c, a, substrate); err != nil {
			return err
		}
	}
	if done, err := dryrun.Finish(c); done {
		return err
	}
	fmt.Fprintf(out, "Created agent %s/%s\n", ns, name)
	if r := harnessRuntime; r != "" {
		fmt.Fprintf(out, "  harness:  %s (%s)\n", o.harness, r)
	} else {
		fmt.Fprintf(out, "  harness:  %s\n", o.harness)
	}
	if o.model != "" {
		fmt.Fprintf(out, "  model:    %s\n", o.model)
	}
	for _, p := range skills {
		fmt.Fprintf(out, "  skill:    %s  %s\n", p.Name, p)
	}
	printMCPs(out, mcps)
	return wait.Wait(ctx, out, c, w, agentKind, a)
}

// build returns a new Agent with only the fields the flags set, so the API's
// defaults decide the rest.
func build(ns, name string, o options) *unstructured.Unstructured {
	a := &unstructured.Unstructured{}
	a.SetGroupVersionKind(agentGVK)
	a.SetNamespace(ns)
	a.SetName(name)
	inline := map[string]any{}
	if o.prompt != "" {
		inline["systemPrompt"] = o.prompt
	}
	if o.description != "" {
		inline["description"] = o.description
	}
	if o.model != "" {
		inline["modelConfig"] = map[string]any{"name": o.model}
	}
	spec := map[string]any{
		"harnessRef": map[string]any{"name": o.harness},
		"template":   map[string]any{"inline": inline},
	}
	if o.local {
		a.SetLabels(map[string]string{localAgentLabel: "true"})
		spec["egressPolicyRefs"] = relayPolicies(o.harness)
	}
	a.Object["spec"] = spec
	return a
}

const localAgentLabel = "airohq.dev/local"

func relayPolicies(name string) []any {
	return []any{map[string]any{"name": name}}
}

// kindRef is a kind an Agent refers to, with how a person reads and names
// it.
type kindRef struct {
	gvk schema.GroupVersionKind
	choice.Kind
}

// An agent needs a Harness and a model, and has neither without the platform.
const agentNeedsOne = "an agent needs one: ask who runs the platform, or add one with `airo apply -f`"

var (
	agents    = kindRef{agentGVK, choice.Kind{Noun: "agent", Plural: "agents", Flag: "--agent", Missing: "make one with `airo agent create`"}}
	harnesses = kindRef{harnessGVK, choice.Kind{Noun: "harness", Plural: "harnesses", Flag: "--harness", Marker: "airohq.dev/default-harness", Note: runtime, Missing: agentNeedsOne}}
	models    = kindRef{modelConfigGVK, choice.Kind{Noun: "model", Plural: "models", Flag: "--model", Marker: "airohq.dev/default-model", Missing: agentNeedsOne}}
)

// choose honours an explicit name. The wizard offers the project's resources
// with the default first. A script accepts the only choice or the default.
func choose(ctx context.Context, c client.Client, ns string, k kindRef, name string, pick func(string, []string) (string, error)) (*unstructured.Unstructured, error) {
	if k.gvk == modelConfigGVK {
		items, err := listModels(ctx, c, ns, name)
		if err != nil {
			return nil, err
		}
		return chooseModel(items, "project "+ns, name, pick)
	}
	items, err := list(ctx, c, ns, k)
	if err != nil {
		return nil, err
	}
	return choice.Choose(items, k.Kind, "project "+ns, name, pick)
}

func listModels(ctx context.Context, c client.Client, ns, name string) ([]unstructured.Unstructured, error) {
	items, err := list(ctx, c, ns, models)
	if err != nil {
		return nil, err
	}
	return availableModels(items, name)
}

// list returns the project's resources of a kind.
func list(ctx context.Context, c client.Client, ns string, k kindRef) ([]unstructured.Unstructured, error) {
	list := &unstructured.UnstructuredList{}
	list.SetGroupVersionKind(k.gvk.GroupVersion().WithKind(k.gvk.Kind + "List"))
	if err := c.List(ctx, list, client.InNamespace(ns)); err != nil {
		if meta.IsNoMatchError(err) {
			// A cluster whose kinds differ from what this version knows.
			return nil, fmt.Errorf("the cluster does not serve %s in %s: agents may be turned off, or this airo does not match the cluster, update it", k.gvk.Kind, k.gvk.GroupVersion())
		}
		return nil, needsAgents.Explain(ns, "agents", fmt.Errorf("list the %s of %s: %w", k.Plural, ns, err))
	}
	return list.Items, nil
}

// runtime is what a Harness runs agents with, such as claude, or empty for a
// Harness this version cannot read.
func runtime(h *unstructured.Unstructured) string {
	for _, r := range runtimes {
		if _, found, _ := unstructured.NestedMap(h.Object, "spec", r); found {
			return r
		}
	}
	return ""
}

// agentKind is what --wait knows of an Agent: it is ready when its Ready
// condition is, and refused when another condition is False for its
// current generation, such as a model its Harness cannot use.
var agentKind = await.Kind{Noun: "agent", State: agentReadiness}

func agentReadiness(ctx context.Context, c client.Client, a *unstructured.Unstructured) await.State {
	s := stateOf(a)
	st := await.State{Ready: s.ready, Seen: s.seen, Refused: s.refused && !s.ready, Why: s.reason}
	if a.GetLabels()[localAgentLabel] == "true" {
		// Kagent may still report missing dependencies from before the CLI
		// finished creating them. Wait for its next reconciliation.
		st.Refused = false
		if st.Ready {
			if _, err := resolveAgentTunnel(ctx, c, a); err != nil {
				st.Ready, st.Why = false, err.Error()
			}
		}
		if !st.Ready && st.Why == "" {
			st.Why = "waiting for the dedicated relay"
		}
	}
	switch {
	case st.Ready || st.Why != "":
	case !s.seen:
		st.Why = "waiting for the cluster to answer"
	default:
		// A cluster whose Agents differ from what this version knows.
		st.Why = "the Agent has no Ready condition: this airo may be too old for the cluster, update it"
	}
	return st
}

// agentState is what an Agent's conditions say.
type agentState struct {
	// ready: the Agent takes sessions.
	ready bool
	// refused: the cluster has read the Agent and turned it down, such as a
	// model its Harness cannot use. Waiting does not change that.
	refused bool
	// seen: the Agent has conditions at all.
	seen bool
	// reason is the message of the first condition that is not met.
	reason string
}

func stateOf(a *unstructured.Unstructured) agentState {
	var s agentState
	conditions, _, _ := unstructured.NestedSlice(a.Object, "status", "conditions")
	for _, item := range conditions {
		cond, _ := item.(map[string]any)
		s.seen = true
		if cond["status"] == "True" {
			s.ready = s.ready || (cond["type"] == "Ready" && current(cond, a.GetGeneration()))
			continue
		}
		if s.reason == "" || (cond["type"] == "Compatible" && cond["status"] == "False" && current(cond, a.GetGeneration())) {
			s.reason, _ = cond["message"].(string)
		}
		if cond["type"] != "Ready" && cond["status"] == "False" && current(cond, a.GetGeneration()) {
			s.refused = true
		}
	}
	return s
}

// current reports whether a condition is about the Agent as it is now. A
// condition without a generation counts as current.
func current(cond map[string]any, generation int64) bool {
	observed, found := cond["observedGeneration"]
	return !found || fmt.Sprint(observed) == fmt.Sprint(generation)
}
