package pixshar

import (
	"context"

	"github.com/jackc/pgx/v5"
)

type usageQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func recordUsage(ctx context.Context, db usageQueryer, kind, source, album string, units int64) error {
	var recorded string
	return db.QueryRow(ctx, `INSERT INTO pixshar_usage_fact(kind,source_id,album_id,units)
		VALUES($1,$2,$3,$4) ON CONFLICT(kind,source_id) DO UPDATE SET source_id=excluded.source_id
		WHERE pixshar_usage_fact.album_id=excluded.album_id AND pixshar_usage_fact.units=excluded.units
		RETURNING source_id`, kind, source, album, units).Scan(&recorded)
}
