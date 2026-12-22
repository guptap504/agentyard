package agy

import (
	"bufio"
	"bytes"
	"errors"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// listModels asks agy which models the user's login can use (agy models:
// a model ID and its name a line, tab-separated; its "Fetching…" notice
// goes to stderr). Without a login it fails, saying to sign in.
var listModels = &harness.ModelLister{
	Args:  []string{"models"},
	Parse: parseModels,
}

func parseModels(out []byte) ([]harness.Model, error) {
	var ms []harness.Model
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		id, name, _ := strings.Cut(strings.TrimSpace(sc.Text()), "\t")
		id, name = strings.TrimSpace(id), strings.TrimSpace(name)
		if id == "" || strings.ContainsAny(id, " ") {
			continue // not a model line
		}
		if name == "" {
			name = id
		}
		ms = append(ms, harness.Model{ID: id, Label: name})
	}
	if len(ms) == 0 {
		return nil, errors.New("agy listed no models: sign in by running agy once")
	}
	return ms, nil
}
