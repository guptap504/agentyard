package cli

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/wire"
)

// scheduleTools are agentyard mcp's for scheduled tasks. It acts as the user,
// so nothing waits.
func scheduleTools(b *uiBackend, def defTool) []hostTool {
	return []hostTool{
		def(wire.MethodSchedules, "See scheduled tasks", wire.SchedulesAbout, obj(map[string]any{}), "read", func(ctx context.Context, _ json.RawMessage) (any, error) {
			a, err := b.Schedules(ctx, control.SchedulesParams{Action: control.SchedulesList})
			if err != nil {
				return nil, err
			}
			out := struct {
				Scheduled []wire.Scheduled  `json:"scheduled"`
				Missing   map[string]string `json:"missing,omitempty"` // by machine: why its aren't here
			}{[]wire.Scheduled{}, a.Missing}
			for _, x := range a.Schedules {
				out.Scheduled = append(out.Scheduled, wire.ScheduledOf(x))
			}
			return out, nil
		}),
		def(wire.MethodSchedule, "Schedule a task", wire.ScheduleAbout+"To change one, delete it and schedule it again.", obj(wire.ScheduleArgs("any agent or subagent, by its address."), "agent", "name", "message"), "change",
			func(ctx context.Context, args json.RawMessage) (any, error) {
				var p wire.ScheduleParams
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				x, err := p.Schedule()
				if err != nil {
					return nil, err
				}
				a, err := b.Schedules(ctx, control.SchedulesParams{Action: control.SchedulesSave, Schedule: &x})
				if err != nil {
					return nil, err
				}
				if a.One == nil {
					return nil, fmt.Errorf("the daemon didn't say what it scheduled")
				}
				return wire.ScheduledOf(*a.One), nil
			}),
		def(wire.MethodUnschedule, "Delete a scheduled task", wire.UnscheduleAbout, obj(map[string]any{"id": argStr("Its id, as agentyard_schedules gives it.")}, "id"), "destructive",
			func(ctx context.Context, args json.RawMessage) (any, error) {
				var p wire.UnscheduleParams
				if err := json.Unmarshal(args, &p); err != nil {
					return nil, err
				}
				_, err := b.Schedules(ctx, control.SchedulesParams{Action: control.SchedulesDelete, ID: p.ID})
				return "deleted " + p.ID, err
			}),
	}
}
