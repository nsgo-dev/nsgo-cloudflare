package live

import (
	"context"
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() { reads["workflows"] = readWorkflows }

func readWorkflows(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := workflows.NewClient(s)
	report[workflows.Retention](t, "retention", nil)(c.Retention(ctx, account))
	for _, w := range first(report(t, "workflows", many[workflows.Workflow])(c.List(ctx, account))) {
		report[workflows.Workflow](t, "workflow", nil)(c.Get(ctx, account, w.Name))
		report(t, "versions", many[workflows.Version])(c.Versions(ctx, account, w.Name))
		list, next, err := c.Instances(ctx, account, w.Name, "", "")
		for _, i := range first(report(t, "instances", many[workflows.Instance])(list, err)) {
			d := report[workflows.Details](t, "instance", nil)(c.Instance(ctx, account, w.Name, i.ID))
			if at := slices.IndexFunc(d.Steps, workflows.Step.HasOutput); at >= 0 {
				report[workflows.StepOutput](t, "step output", nil)(c.StepOutput(ctx, account, w.Name, i.ID, d.Steps[at]))
			}
		}
		if next != "" {
			more, _, err := c.Instances(ctx, account, w.Name, "", next)
			report(t, "more instances", many[workflows.Instance])(more, err)
			if len(more) > 0 && len(list) > 0 && more[0].ID == list[0].ID {
				t.Error("the second page of instances is the first again")
			}
		}
	}
}
