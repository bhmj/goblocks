package dbase

import (
	"context"
	"regexp"
	"time"

	"github.com/bhmj/goblocks/dbase/abstract"
	"github.com/bhmj/goblocks/dbase/postgresql"
	"github.com/bhmj/goblocks/lifecycle"
	"github.com/bhmj/goblocks/log"
)

type Config struct {
	Type       string `yaml:"type" description:"DB type" default:"postgres" choice:"postgres,mysql,sqlite,oracle,sqlserver"`
	ConnString string `yaml:"connString" description:"DB connection string" required:"true" secret:"true"`
	Migrations string `yaml:"migrations" description:"DB migrations path"`
}

const SkipMigration int = 1

// New connects to the database and applies migrations. Inside a goblocks app the connection stays usable
// after ctx is cancelled and is closed when all services have stopped. Otherwise it is closed on ctx cancellation.
func New(ctx context.Context, logger log.MetaLogger, cfg Config, options ...int) abstract.DB {
	var err error

	var db abstract.DB

	if cfg.Type != "postgres" {
		logger.Error("unsupported DB type", log.String("type", cfg.Type))
		return nil
	}

	// get DB name from connection string
	reDBName := regexp.MustCompile(`dbname=(\w+)`)
	res := reDBName.FindStringSubmatch(cfg.ConnString)
	dbName := "?"
	if res != nil {
		dbName = res[1]
	}

	// queries must work until the pool is closed, not until ctx is cancelled
	dbCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	// ...except for startup, which has to be interruptible
	stopWatching := context.AfterFunc(ctx, cancel)

	// dumb
	delay := time.Second
	retries := 10
	for i := range retries {
		db, err = postgresql.New(dbCtx, cfg.ConnString) // establishes one connection!
		if err != nil {
			logger.Error("postgresql.New", log.Error(err), log.String("dbname", dbName))
			if ctx.Err() != nil {
				break
			}
			if i < retries-1 {
				time.Sleep(delay)
				delay = (delay * 120) / 100 //nolint:mnd
			}
		} else {
			break
		}
	}
	if err != nil {
		cancel()
		return nil
	}

	logger.Info("connecting to database", log.String("name", dbName))
	closeDB := func() {
		cancel() // interrupts running queries, otherwise Close() would wait for them
		db.Close()
	}
	managed := lifecycle.OnShutdown(ctx, closeDB)
	if !managed {
		go func() { <-ctx.Done(); closeDB() }()
	}

	if err = db.Connect(); err != nil {
		logger.Error("DB.connect", log.Error(err), log.String("dbname", dbName))
		return nil
	}

	skip := false
	for _, op := range options {
		if op == SkipMigration {
			skip = true
		}
	}
	if !skip {
		migrator := NewMigrator(db, logger)
		if err = migrator.Migrate(cfg.Migrations); err != nil {
			logger.Error("migration", log.Error(err), log.String("dbname", dbName))
			return nil
		}
	}

	if managed {
		stopWatching()
	}

	return db
}
