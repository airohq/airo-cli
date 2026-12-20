package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
)

// A2A 1.0, JSON-RPC binding. Keep SDK types out of the terminal model.
const (
	stateSubmitted     = string(a2a.TaskStateSubmitted)
	stateWorking       = string(a2a.TaskStateWorking)
	stateCompleted     = string(a2a.TaskStateCompleted)
	stateFailed        = string(a2a.TaskStateFailed)
	stateCanceled      = string(a2a.TaskStateCanceled)
	stateRejected      = string(a2a.TaskStateRejected)
	stateInputRequired = string(a2a.TaskStateInputRequired)
	stateAuthRequired  = string(a2a.TaskStateAuthRequired)
)

// event is what one stream object means to the command.
type event struct {
	// taskID is the current turn, used only to cancel that turn explicitly.
	taskID string
	// contextID is the session's ID.
	contextID string
	// state is the task's state, or empty when the object has none.
	state string
	// text is the agent's text in this object.
	text string
	// block names what the text belongs to, such as an artifact's ID. Text of
	// one block is one run, sent in pieces. Empty for a whole message.
	block string
	// snapshot is true for text that a task holds already, which earlier
	// objects of the stream may have carried.
	snapshot bool
	// whole is true for a block's text that is all of it so far, not a piece
	// to add: an artifact update without append.
	whole bool
	// reply is true for a message that answers in place of a task.
	reply bool
	// tool is the agent's use of a tool, or nil.
	tool *toolUse
}

// toolUse is a tool call, or the result of one.
type toolUse struct {
	id, name string
	// result is true for a result, and false for a call.
	result bool
	// args are the call's arguments.
	args map[string]any
	// failed is true for a result that is an error, and output is what the
	// tool returned.
	failed bool
	output any
}

func events(value a2a.Event) []event {
	switch v := value.(type) {
	case *a2a.Task:
		var es []event
		for _, a := range v.Artifacts {
			if a == nil {
				continue
			}
			if text := partsText(a.Parts); text != "" {
				es = append(es, event{contextID: v.ContextID, text: text, block: string(a.ID), snapshot: true})
			}
		}
		return append(es, event{taskID: string(v.ID), contextID: v.ContextID, state: string(v.Status.State), text: agentText(v.Status.Message), snapshot: true})
	case *a2a.Message:
		return []event{{contextID: v.ContextID, text: agentText(v), reply: v.Role != a2a.MessageRoleUser}}
	case *a2a.TaskStatusUpdateEvent:
		return []event{{taskID: string(v.TaskID), contextID: v.ContextID, state: string(v.Status.State), text: agentText(v.Status.Message)}}
	case *a2a.TaskArtifactUpdateEvent:
		e := event{taskID: string(v.TaskID), contextID: v.ContextID, whole: !v.Append}
		var tools []event
		if a := v.Artifact; a != nil {
			e.text, e.block = partsText(a.Parts), string(a.ID)
			for _, p := range a.Parts {
				if p != nil {
					if t := toolActivity(p); t != nil {
						tools = append(tools, event{taskID: e.taskID, contextID: e.contextID, tool: t})
					}
				}
			}
		}
		if len(tools) > 0 && e.text == "" {
			return tools
		}
		return append([]event{e}, tools...)
	}
	return nil
}

// agentText is a message's text, unless the person wrote it.
func agentText(m *a2a.Message) string {
	if m == nil || m.Role == a2a.MessageRoleUser {
		return ""
	}
	return partsText(m.Parts)
}

func partsText(parts a2a.ContentParts) string {
	var b strings.Builder
	for _, p := range parts {
		if p != nil {
			b.WriteString(p.Text())
		}
	}
	return b.String()
}

// a2aClient sends prompts to the agents' API as the signed-in person.
type a2aClient struct {
	http *http.Client
	// url is the API's address, without the agent's path.
	url string
	// token returns the person's bearer token. It is called for every
	// request, because the token expires.
	token func() (string, error)
}

func (c *a2aClient) endpoint(ns, agent string) string {
	return strings.TrimRight(c.url, "/") + agentPathPrefix + url.PathEscape(ns) + "/" + url.PathEscape(agent)
}

func (c *a2aClient) headers() (a2aclient.ServiceParams, error) {
	token, err := c.token()
	if err != nil {
		return nil, err
	}
	return a2aclient.ServiceParams{"Authorization": {"Bearer " + token}, "A2A-Version": {string(a2a.Version)}}, nil
}

func (c *a2aClient) send(ctx context.Context, ns, agent, contextID, prompt string, files []attachment, handle func(event) bool) error {
	target := c.endpoint(ns, agent)
	client := a2aclient.NewJSONRPCTransport(target, c.http)
	headers, err := c.headers()
	if err != nil {
		return err
	}
	msg := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(prompt))
	msg.ContextID = contextID
	for _, file := range files {
		part := a2a.NewRawPart(file.data)
		part.Filename, part.MediaType = file.name, file.mediaType
		msg.Parts = append(msg.Parts, part)
	}
	for value, err := range client.SendStreamingMessage(ctx, headers, &a2a.SendMessageRequest{Message: msg}) {
		if err != nil {
			return apiError(target, err)
		}
		for _, e := range events(value) {
			if !handle(e) {
				return nil
			}
		}
	}
	return nil
}

func (c *a2aClient) tasks(ctx context.Context, ns, agent, contextID string, artifacts bool) ([]*a2a.Task, error) {
	target := c.endpoint(ns, agent)
	client := a2aclient.NewJSONRPCTransport(target, c.http)
	var all []*a2a.Task
	seen := map[string]bool{}
	p := &a2a.ListTasksRequest{ContextID: contextID, PageSize: 100, IncludeArtifacts: artifacts}
	for {
		headers, err := c.headers()
		if err != nil {
			return nil, err
		}
		headers["Accept"] = []string{"application/json"}
		page, err := client.ListTasks(ctx, headers, p)
		if err != nil {
			return nil, apiError(target, err)
		}
		all = append(all, page.Tasks...)
		// A token that comes back again would never end.
		if page.NextPageToken == "" || seen[page.NextPageToken] {
			return all, nil
		}
		seen[page.NextPageToken] = true
		p.PageToken = page.NextPageToken
	}
}

func (c *a2aClient) cancel(ctx context.Context, ns, agent, id string) (*a2a.Task, error) {
	target := c.endpoint(ns, agent)
	headers, err := c.headers()
	if err != nil {
		return nil, err
	}
	task, err := a2aclient.NewJSONRPCTransport(target, c.http).CancelTask(ctx, headers, &a2a.CancelTaskRequest{ID: a2a.TaskID(id)})
	if err != nil {
		return nil, apiError(target, err)
	}
	return task, nil
}

var (
	errSignIn   = errors.New("the agents' API did not accept your sign-in: sign in again with `airo login`")
	errNoAccess = errors.New("you have no access to this tenant's agents: ask a platform admin")
	// ErrNotFound is the error for a session or a turn the agent does not
	// have for the person.
	ErrNotFound = errors.New("the agent has no such session")
)

func apiError(target string, err error) error {
	switch {
	case errors.Is(err, a2a.ErrUnauthenticated):
		return errSignIn
	case errors.Is(err, a2a.ErrUnauthorized):
		return errNoAccess
	case errors.Is(err, a2a.ErrTaskNotFound):
		return ErrNotFound
	case errors.Is(err, a2a.ErrVersionNotSupported):
		return fmt.Errorf("the agents' API does not speak A2A %s: update airo (%w)", a2a.Version, err)
	}
	return fmt.Errorf("agents' API at %s: %w", target, err)
}
