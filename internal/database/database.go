// Package database owns the MariaDB/MySQL connection, the automatic GORM
// migrations and the first boot seed data.
//
// The database is always external to the container (DB_HOST defaults to
// host.docker.internal), and every node of a cluster points to the same
// database, which is what keeps monitors and heartbeats synchronised.
package database

import (
	"context"
	"database/sql"
	"fmt"
	stdlog "log"
	"log/slog"
	"os"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/ivancarlosti/up/internal/boot"
	"github.com/ivancarlosti/up/internal/config"
	"github.com/ivancarlosti/up/internal/i18n"
	"github.com/ivancarlosti/up/internal/models"
)

// Connect opens the database, retrying with an exponential backoff so the
// container can start together with its database.
//
// The retry never gives up: a process without a database cannot serve anything,
// but it can SAY what it is waiting for. The listener is already open and the
// bootstrap engine answers /api/boot with the classified error (see
// internal/boot), so exiting after a fixed window would only replace a readable
// page with a crash loop that restarts the 90 seconds over and over. It returns
// only when the context is cancelled (the process was asked to stop).
//
// retry is the "try now" signal of the boot screen (see boot.Retry): a click
// skips the rest of the backoff and reconnects at once, which is what an
// operator who has just fixed the DSN expects. A nil signal is tolerated and
// leaves the plain timer.
func Connect(ctx context.Context, cfg *config.Config, log *slog.Logger, state *boot.State, retry *boot.Retry) (*gorm.DB, error) {
	logLevel := gormlogger.Warn
	if cfg.LogLevel == "debug" {
		logLevel = gormlogger.Info
	}

	// A "record not found" is a normal answer for the lookups that guard the
	// first boot seed or a deleted row, so it must not be printed as an error
	// (gormlogger.Default logs it together with its SQL statement).
	//
	// About what a slow query line looks like:
	//
	//	2026/11/01 16:29:30 github.com/ivancarlosti/up/internal/services/stats.go:658 SLOW SQL >= 500ms
	//
	// The `github.com/...` prefix is a FILE NAME, not a request: the image is
	// built with -trimpath (see Dockerfile), so the compiler records every source
	// path as the module path of go.mod instead of the build directory, and
	// GORM prints the caller of the statement (utils.FileWithLineNum) verbatim.
	// Nothing in this process talks to GitHub; the only outbound traffic is to the
	// monitored targets, the peers of a cluster, the PageSpeed API, SMTP and the
	// identity provider, each only when it is configured.
	dbLogger := gormlogger.New(
		stdlog.New(os.Stdout, "", stdlog.LstdFlags),
		gormlogger.Config{
			// 500 ms keeps a busy cluster quiet: with the periodic reconciliation
			// fanning out, a 200 ms threshold warns about queries that are merely
			// unlucky, not slow.
			SlowThreshold:             500 * time.Millisecond,
			LogLevel:                  logLevel,
			IgnoreRecordNotFoundError: true,
			Colorful:                  false, // docker logs have no TTY colours
		},
	)

	gormCfg := &gorm.Config{
		// Every timestamp in Up is UTC; the UI converts to the local zone.
		NowFunc:                func() time.Time { return time.Now().UTC() },
		SkipDefaultTransaction: true,
		Logger:                 dbLogger,
	}

	var (
		db      *gorm.DB
		err     error
		backoff = time.Second
		start   = time.Now()
	)

	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		db, err = gorm.Open(mysql.Open(cfg.DSN()), gormCfg)
		if err == nil {
			var sqlDB *sql.DB
			if sqlDB, err = db.DB(); err == nil {
				err = sqlDB.Ping()
			}
			if err == nil {
				// The dashboard decoration runs its reads concurrently (see
				// MonitorService.gatherSources) and a listing uses about ten of
				// them. Keeping only five connections idle made a burst of
				// listings - a reload, two browser tabs - pay the handshake and the
				// authentication of a new connection for each read while the probes
				// were writing. Idle connections are cheap; the cap still bounds the
				// server.
				sqlDB.SetMaxOpenConns(30)
				sqlDB.SetMaxIdleConns(20)
				sqlDB.SetConnMaxLifetime(30 * time.Minute)
				log.Info("database connection established",
					"dsn", cfg.SafeDSN(), "attempts", attempt,
					"took_ms", time.Since(start).Milliseconds())
				return db, nil
			}
		}

		code, detail := boot.Classify(err)
		if code == "" {
			// An error the classifier does not know is still a connection that
			// did not work: report it as unreachable, with the driver message.
			code, detail = i18n.CodeDatabaseUnreachable, err.Error()
		}
		state.Retry(attempt, code, detail, backoff)
		log.Warn("database not ready yet, retrying",
			"attempt", attempt, "in", backoff.String(), "code", code, "error", err)

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-retry.Chan():
			// The boot screen asked to try now: skip the rest of the backoff.
			log.Info("database connection retry requested by the web interface",
				"attempt", attempt)
		case <-time.After(backoff):
		}
		if backoff < 8*time.Second {
			backoff *= 2
		}
	}
}

// MigrationModels is the ordered list of tables created/updated on boot.
func MigrationModels() []any {
	return []any{
		&models.Setting{},
		&models.Monitor{},
		&models.MonitorNotification{},
		&models.MonitorGroup{},
		&models.MonitorGroupMember{},
		&models.MonitorTemplate{},
		&models.MonitorCertificate{},
		&models.MonitorDomain{},
		// Web performance (PageSpeed Insights): the last observation of each
		// monitor and the history the admin page charts.
		&models.MonitorLighthouse{},
		&models.LighthouseRun{},
		&models.WhoisParser{},
		&models.MonitorState{},
		&models.Heartbeat{},
		&models.HeartbeatRollup{},
		// The newest verdict of every node about every monitor: one row per
		// (monitor, node), read by the cluster voting on every listing. It is a
		// derived table (see models.MonitorNodeState) and the boot seeds it from
		// the heartbeats, so an existing installation gains it without losing a
		// single vote.
		&models.MonitorNodeState{},
		&models.Notification{},
		&models.NotificationLog{},
		&models.NotificationLock{},
		// The SMTP notification pool: alerts held for a channel's window and
		// delivered together in one e-mail.
		&models.NotificationPoolBatch{},
		&models.NotificationPoolItem{},
		// Hardware monitoring (docs/hardware-monitoring.md): the machines the
		// Beszel agents report, who owns the connection to each one, and the
		// samples the charts read.
		&models.System{},
		&models.SystemLease{},
		&models.SystemMetric{},
		&models.SystemContainer{},
		&models.SystemContainerMetric{},
		&models.SystemSmart{},
		// The alert rules of a machine and the channels they notify. The rules
		// travel to the peers inside the system payload; the latch they carry and
		// the links stay local (docs/hardware-monitoring.md).
		&models.SystemAlert{},
		&models.SystemNotification{},
		&models.Node{},
		&models.ClusterSettings{},
		&models.SyncPeer{},
		// The nodes THIS node removed from its own registry: the membership is
		// learned from a peer's ping (§9), so the removal needs a memory or the
		// next ping teaches the node back.
		&models.SyncForgottenNode{},
		// Synchronisation (docs/clustering-modes.md, phase 2).
		&models.SyncOutbox{},
		&models.SyncObject{},
		&models.SyncConflict{},
		&models.SyncPendingLink{},
		&models.SyncDeadLetter{},
		&models.PeerVote{},
		&models.StatusPage{},
		&models.StatusPageMonitor{},
		&models.StatusPageGroupLink{},
		&models.StatusPageSubscriber{},
		&models.SubscriptionIncident{},
		&models.SubscriptionNotice{},
		&models.APIToken{},
		&models.IPRule{},
	}
}

// Migrate runs the automatic GORM migrations.
func Migrate(db *gorm.DB, log *slog.Logger) error {
	if err := db.AutoMigrate(MigrationModels()...); err != nil {
		return fmt.Errorf("running automatic migrations: %w", err)
	}
	if err := dropLegacyIndexes(db, log); err != nil {
		return err
	}
	if err := widenLighthousePrimaryKey(db, log); err != nil {
		return err
	}
	if err := narrowPeerVotePrimaryKey(db, log); err != nil {
		return err
	}
	log.Info("database schema up to date", "tables", len(MigrationModels()))
	return nil
}

// legacyIndexes are the indexes an older schema carried and the current models
// no longer declare. AutoMigrate only ever ADDS what is missing - it never drops
// anything, so a rename or a merge of two indexes has to be spelled out.
var legacyIndexes = []struct {
	model any
	name  string
}{
	// idx_heartbeats_status indexed `status` on its own. No query filters on a
	// status without a monitor and a time range, so the index was never picked
	// by the optimizer and only made every insert more expensive. idx_hb_stats
	// now carries `status` as its third column, where it is actually read.
	{model: &models.Heartbeat{}, name: "idx_heartbeats_status"},
}

// dropLegacyIndexes removes the indexes AutoMigrate would leave behind.
// Idempotent: an index that is already gone is skipped.
func dropLegacyIndexes(db *gorm.DB, log *slog.Logger) error {
	for _, legacy := range legacyIndexes {
		if !db.Migrator().HasIndex(legacy.model, legacy.name) {
			continue
		}
		if err := db.Migrator().DropIndex(legacy.model, legacy.name); err != nil {
			return fmt.Errorf("dropping legacy index %s: %w", legacy.name, err)
		}
		log.Info("legacy index dropped", "index", legacy.name)
	}
	return nil
}
