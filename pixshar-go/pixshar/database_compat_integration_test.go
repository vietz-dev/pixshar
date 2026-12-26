package pixshar

import (
	"context"
	"os"
	"testing"

	"go.laravel.com/config"
)

func TestApprovedLegacyDatabaseURLWithPublicSchemaConnects(t *testing.T) {
	newPhotoRetryFixture(t)
	dsn := os.Getenv("DATABASE_URL") + "?schema=public"
	app := New(config.NewEnv(map[string]string{"DATABASE_URL": dsn}))
	if app.DB == nil {
		t.Fatalf("parse legacy database URL: %v", app.initErr)
	}
	defer app.DB.Close()
	if err := app.DB.Ping(context.Background()); err != nil {
		t.Fatalf("connect using the existing Prisma-style database URL: %v", err)
	}
}
