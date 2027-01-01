package cli

import (
	"context"
	"errors"
	"strings"

	"github.com/guptap504/agentyard/internal/control"
)

func (b *uiBackend) Schedules(ctx context.Context, p control.SchedulesParams) (control.SchedulesAnswer, error) {
	src, err := b.src(ctx)
	if err != nil {
		return control.SchedulesAnswer{}, err
	}
	c, ok := src.(control.Scheduler)
	if !ok {
		return control.SchedulesAnswer{}, errors.New("this daemon has no scheduled tasks: agentyard daemon restart")
	}
	a, err := c.Schedules(ctx, p)
	if err != nil && strings.Contains(err.Error(), "unknown method "+control.MethodSchedules) {
		return a, errors.New("the daemon is older than this app and has no scheduled tasks: restart it (agentyard daemon restart; agents keep running)")
	}
	return a, err
}
