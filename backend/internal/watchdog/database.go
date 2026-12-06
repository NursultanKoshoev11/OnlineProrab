package watchdog

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Queryer is the slice of pgxpool.Pool the watchdog needs. Keeping it this
// small lets the tests hand in a fake instead of standing up Postgres.
type Queryer interface {
	Ping(ctx context.Context) error
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// DatabaseProbe checks that Postgres answers, and how quickly. A database
// that is up but slow is the shape most outages take here: the API stays
// green on /health while every request crawls.
type DatabaseProbe struct {
	DB Queryer
	// SlowAfter marks a successful but sluggish answer as a failure.
	SlowAfter time.Duration
	Timeout   time.Duration
}

// Name reports the check's identity.
func (p DatabaseProbe) Name() string { return "База данных" }

// Probe pings the database and times a trivial query.
func (p DatabaseProbe) Probe(ctx context.Context) Status {
	if p.DB == nil {
		return Status{Name: p.Name(), Detail: "Подключение к базе не настроено"}
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	started := time.Now()
	if err := p.DB.Ping(ctx); err != nil {
		return Status{Name: p.Name(), Detail: fmt.Sprintf("База не отвечает: %v", err)}
	}

	var connections int
	err := p.DB.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()`).
		Scan(&connections)
	took := time.Since(started).Round(time.Millisecond)
	if err != nil {
		return Status{Name: p.Name(), Detail: fmt.Sprintf("Запрос к базе не прошёл: %v", err)}
	}

	detail := fmt.Sprintf("Ответила за %s, открытых соединений %d", took, connections)
	slowAfter := p.SlowAfter
	if slowAfter <= 0 {
		slowAfter = 2 * time.Second
	}
	if took > slowAfter {
		return Status{Name: p.Name(), Detail: detail + fmt.Sprintf(" — медленнее порога %s", slowAfter)}
	}
	return Status{Name: p.Name(), OK: true, Detail: detail}
}
