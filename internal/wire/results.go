package wire

import "slices"

// The result tools: an agent publishes what it made for the user (a report,
// a page, a picture, a PDF…), and agentyard keeps its own copy, which the app
// shows (internal/results).
const (
	MethodResultPublish = "result_publish"
	MethodResultList    = "result_list"
	// MethodResultPart brings a part of a file of the next one. It's no
	// tool: agentyard guest mcp reads the files where the agent runs and
	// sends them before result_publish.
	MethodResultPart = "result_part"
)

// ResultMethods are the result tools, and result_part.
var ResultMethods = []string{MethodResultPublish, MethodResultList, MethodResultPart}

// IsResult reports whether method is one of them.
func IsResult(method string) bool { return slices.Contains(ResultMethods, method) }

// ResultPart is a part of a file: Upload is "" for the first of all, and what
// that was answered with after it.
type ResultPart struct {
	Upload string `json:"upload,omitempty"`
	Name   string `json:"name"`
	Data   []byte `json:"data"`
}

// ResultParted is its answer.
type ResultParted struct {
	Upload string `json:"upload"`
}

// ResultPublish publishes the files sent as Upload.
type ResultPublish struct {
	Upload string `json:"upload"`
	Title  string `json:"title,omitempty"`
	Note   string `json:"note,omitempty"`
	Main   string `json:"main,omitempty"`
	Update string `json:"update,omitempty"`
}

// ResultLine is a result as its agent sees it.
type ResultLine struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Version   int    `json:"version"`
	Shows     string `json:"shows"` // its main file
	Kind      string `json:"kind"`
	Note      string `json:"note,omitempty"`
	Published string `json:"published"`
	Seen      bool   `json:"seen_by_user"`
}
