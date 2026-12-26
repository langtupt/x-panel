package audit

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

type fakeDB struct{ written int }

func (f *fakeDB) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	if ctx.Err() == nil {
		f.written++
	}
	return pgconn.CommandTag{}, ctx.Err()
}

func TestRecordAfterClientLeft(t *testing.T) {
	db := &fakeDB{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the browser closed the connection
	(&Logger{pool: db, log: slog.New(slog.NewTextHandler(io.Discard, nil))}).Record(ctx, Entry{Action: "user.delete"})
	if db.written != 1 {
		t.Fatal("action not recorded")
	}
}
