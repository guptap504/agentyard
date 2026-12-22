package opencode

import (
	"bufio"
	"bytes"
	"errors"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// listModels asks OpenCode for the models of the providers it has a login
// for (opencode models: one provider/model a line). --standalone runs a
// private server for the one command, so the user's OpenCode service is
// never started for it.
var listModels = &harness.ModelLister{
	Args:  []string{"models", "--standalone"},
	Parse: parseModels,
}

func parseModels(out []byte) ([]harness.Model, error) {
	var ms []harness.Model
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		id := strings.TrimSpace(sc.Text())
		prov, model, ok := strings.Cut(id, "/")
		if !ok || prov == "" || model == "" || strings.ContainsAny(id, " \t") {
			continue // not a model line (a notice, a log line)
		}
		m := harness.Model{ID: id, Label: model, Detail: prov}
		if p, ok := providerByID(prov); ok {
			m.Detail = p.Label
		}
		ms = append(ms, m)
	}
	if len(ms) == 0 {
		return nil, errors.New("OpenCode listed no models: sign in to a provider with opencode auth login")
	}
	return ms, nil
}
