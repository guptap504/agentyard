package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/guptap504/agentyard/internal/control"
)

func (b *uiBackend) Results(ctx context.Context, p control.ResultsParams) (control.ResultsAnswer, error) {
	src, err := b.src(ctx)
	if err != nil {
		return control.ResultsAnswer{}, err
	}
	c, ok := src.(control.Resulter)
	if !ok {
		return control.ResultsAnswer{}, errors.New("this daemon keeps no results: agentyard daemon restart")
	}
	a, err := c.Results(ctx, p)
	if err != nil && strings.Contains(err.Error(), "unknown method "+control.MethodResults) {
		return a, errors.New("the daemon is older than this app and keeps no results: restart it (agentyard daemon restart; agents keep running)")
	}
	return a, err
}
