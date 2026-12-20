package agent

import (
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

// kagent agent path: an Agent's A2A endpoint is <url>/agents/<namespace>/<name>.
const agentPathPrefix = "/agents/"

// kagent's A2A metadata, read from a task and from its messages and
// artifacts: when it was created, as RFC 3339. The protocol itself only has
// the time of a task's last state.
const (
	metaTaskCreated = "kagent.dev/a2a/task-created-at"
	metaPosition    = "kagent.dev/a2a/timeline-position"
)

// kagent's A2A tool activity: a data part whose metadata names it a tool call
// or a tool's result. The data holds the call's id and name, and its args or
// its response. Each is an artifact of its own, and closes the text run
// before it.
const (
	metaPartType     = "kagent.dev/a2a/part-type"
	partToolCall     = "function_call"
	partToolResponse = "function_response"
)

// toolActivity reads a kagent tool call or result. It is nil for any other part.
func toolActivity(p *a2a.Part) *toolUse {
	kind, _ := p.Metadata[metaPartType].(string)
	if kind != partToolCall && kind != partToolResponse {
		return nil
	}
	data, _ := p.Data().(map[string]any)
	t := &toolUse{result: kind == partToolResponse}
	t.id, _ = data["id"].(string)
	t.name, _ = data["name"].(string)
	if t.result {
		// kagent wraps the result as {"result": ..., "isError": true}.
		response, _ := data["response"].(map[string]any)
		t.output = response["result"]
		t.failed, _ = response["isError"].(bool)
	} else {
		t.args, _ = data["args"].(map[string]any)
	}
	return t
}

// wireTime reads a time of the wire, RFC 3339. It is zero for anything else.
func wireTime(v any) time.Time {
	s, _ := v.(string)
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
