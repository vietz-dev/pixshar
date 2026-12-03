package bootstrap

import (
	"context"
	"flag"
	"fmt"

	laravel "go.laravel.com"
	"go.laravel.com/console"
	"pixshar-go/pixshar"
)

type domainCommand struct {
	name, description string
	run               func(context.Context, *pixshar.App, *console.Console) error
}

func (c domainCommand) Name() string        { return c.name }
func (c domainCommand) Description() string { return c.description }
func (c domainCommand) Run(ctx context.Context, out *console.Console) error {
	app := pixshar.From(ctx)
	if err := app.Check(); err != nil {
		return err
	}
	return c.run(ctx, app, out)
}

type adoptLegacy struct{ drained bool }

func (*adoptLegacy) Name() string { return "pixshar:adopt-legacy-jobs" }
func (*adoptLegacy) Description() string {
	return "Adopt queued photo deliveries and interrupted archive builds"
}
func (c *adoptLegacy) Flags(flags *flag.FlagSet) {
	flags.BoolVar(&c.drained, "legacy-drained", false, "Confirm that all writers to the target database have stopped")
}
func (c *adoptLegacy) Run(ctx context.Context, out *console.Console) error {
	if !c.drained {
		return fmt.Errorf("drain legacy writers and supply --legacy-drained")
	}
	app := pixshar.From(ctx)
	if err := app.Check(); err != nil {
		return err
	}
	photos, archives, err := app.AdoptLegacy(ctx)
	if err == nil {
		out.Linef("Adopted %d photo deliveries and %d interrupted archive builds", photos, archives)
	}
	return err
}

func commands() []laravel.Command {
	return []laravel.Command{
		domainCommand{"pixshar:migrate", "Apply Pixshar's PostgreSQL schema", func(ctx context.Context, app *pixshar.App, _ *console.Console) error {
			return app.Migrate(ctx, "../apps/api/prisma/migrations")
		}},
		domainCommand{"pixshar:seed", "Create the initial credential account", func(ctx context.Context, app *pixshar.App, _ *console.Console) error {
			return app.Seed(ctx)
		}},
		domainCommand{"pixshar:work", "Process uploads and archives from PostgreSQL", func(ctx context.Context, app *pixshar.App, _ *console.Console) error {
			metrics, err := app.OpenMetrics()
			if err != nil {
				return err
			}
			if metrics != nil {
				defer metrics.Close()
			}
			return app.Work(ctx)
		}},
		&adoptLegacy{},
	}
}
