package versions

import "time"

// Result is what trying a version found (internal/selfcheck).
type Result struct {
	// Failed is the check it didn't pass ("": it passed them all), as said
	// after "the check that", and Why what happened.
	Failed string        `json:"failed,omitempty"`
	Why    string        `json:"why,omitempty"`
	Took   time.Duration `json:"took"`
}

// EnvCheckHome names, to the process that tries a version, the empty home
// folder made for it: the same as its HOME, so it can't be started on
// somebody's own by mistake.
const EnvCheckHome = "AGENTYARD_CHECK_HOME"
