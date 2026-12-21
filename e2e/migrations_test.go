package e2e

import (
	"context"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

func appliedMigrations(t *testing.T, databaseURL string) []int64 {
	t.Helper()
	rows, err := servertest.Connect(t, databaseURL).Query(context.Background(),
		"SELECT version FROM schema_migrations ORDER BY version")
	if err != nil {
		t.Fatalf("reading schema_migrations: %v", err)
	}
	var versions []int64
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			t.Fatal(err)
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return versions
}

func countMsg(logs []servertest.LogLine, msg string) int {
	n := 0
	for _, l := range logs {
		if l.Msg() == msg {
			n++
		}
	}
	return n
}

func TestStartupMigratesTheDatabase(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv := servertest.Start(t, env)

	versions := appliedMigrations(t, env["DATABASE_URL"])
	if len(versions) == 0 || versions[0] != 1 {
		t.Fatalf("applied migrations = %v, want a list starting at 1", versions)
	}
	if got := countMsg(srv.Logs(), "migration applied"); got != len(versions) {
		t.Errorf("logged %d applied migrations, database records %d", got, len(versions))
	}

	// The first migration creates the tenants table (SPEC §2).
	var exists bool
	err := servertest.Connect(t, env["DATABASE_URL"]).QueryRow(context.Background(),
		"SELECT to_regclass('public.tenants') IS NOT NULL").Scan(&exists)
	if err != nil || !exists {
		t.Fatalf("tenants table missing after startup (err=%v)", err)
	}
}

func TestRestartAppliesNothingNew(t *testing.T) {
	env := servertest.DefaultEnv(t)
	servertest.Start(t, env).Stop(t)

	srv := servertest.Start(t, env)

	if got := countMsg(srv.Logs(), "migration applied"); got != 0 {
		t.Fatalf("second start applied %d migrations, want 0", got)
	}
}

func TestTwoCopiesStartingTogetherMigrateExactlyOnce(t *testing.T) {
	env := servertest.DefaultEnv(t)

	servers := servertest.StartMany(t, env, 2)

	applied := 0
	for _, s := range servers {
		applied += countMsg(s.Logs(), "migration applied")
	}
	versions := appliedMigrations(t, env["DATABASE_URL"])
	if applied != len(versions) {
		t.Fatalf("the two copies applied %d migrations in total, want %d (each once)", applied, len(versions))
	}
}

func TestAutoMigrateFalseSkipsMigrations(t *testing.T) {
	env := servertest.DefaultEnv(t)
	env["AUTO_MIGRATE"] = "false"

	srv := servertest.Start(t, env)

	if got := countMsg(srv.Logs(), "migration applied"); got != 0 {
		t.Errorf("applied %d migrations with AUTO_MIGRATE=false, want 0", got)
	}
	var exists bool
	err := servertest.Connect(t, env["DATABASE_URL"]).QueryRow(context.Background(),
		"SELECT to_regclass('public.schema_migrations') IS NOT NULL").Scan(&exists)
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Error("schema_migrations exists, want the database left untouched")
	}
}
