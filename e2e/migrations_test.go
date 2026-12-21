package e2e

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/migrate"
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

func tableExists(t *testing.T, databaseURL, table string) bool {
	t.Helper()
	var exists bool
	err := servertest.Connect(t, databaseURL).QueryRow(context.Background(),
		"SELECT to_regclass('public.' || $1) IS NOT NULL", table).Scan(&exists)
	if err != nil {
		t.Fatal(err)
	}
	return exists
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
	if !tableExists(t, env["DATABASE_URL"], "tenants") {
		t.Fatal("tenants table missing after startup")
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

	srv := servertest.Launch(t, env)
	r := call(t, srv.URL, "GET", "/healthz", nil, nil)
	wantStatus(t, r, http.StatusOK)

	if got := countMsg(srv.Logs(), "migration applied"); got != 0 {
		t.Errorf("applied %d migrations with AUTO_MIGRATE=false, want 0", got)
	}
	if tableExists(t, env["DATABASE_URL"], "schema_migrations") {
		t.Error("schema_migrations exists, want the database left untouched")
	}
}

func TestHealthzAnswersWhileWaitingForTheMigrationLockThenMigrates(t *testing.T) {
	env := servertest.DefaultEnv(t)
	holder := servertest.Connect(t, env["DATABASE_URL"])
	ctx := context.Background()
	if _, err := holder.Exec(ctx, "SELECT pg_advisory_lock($1)", migrate.LockKey); err != nil {
		t.Fatal(err)
	}

	srv := servertest.Launch(t, env)

	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz while waiting for the lock = %d, want 200", resp.StatusCode)
	}
	time.Sleep(300 * time.Millisecond)
	if got := countMsg(srv.Logs(), "migration applied"); got != 0 {
		t.Fatalf("applied %d migrations while another session held the lock, want 0", got)
	}

	if _, err := holder.Exec(ctx, "SELECT pg_advisory_unlock($1)", migrate.LockKey); err != nil {
		t.Fatal(err)
	}
	srv.AwaitStarted(t)
	if len(appliedMigrations(t, env["DATABASE_URL"])) == 0 {
		t.Fatal("no migrations applied after the lock was released")
	}
}

func TestCopyWithoutAutoMigrateStartsOnceAnotherCopyHasMigrated(t *testing.T) {
	env := servertest.DefaultEnv(t)
	waiting := env.With("AUTO_MIGRATE", "false")

	srv := servertest.Launch(t, waiting)
	r := call(t, srv.URL, "POST", "/api/v1/setup", map[string]string{"email": adminEmail, "password": adminPassword}, nil)
	wantStatus(t, r, http.StatusServiceUnavailable)

	servertest.Start(t, env)
	srv.AwaitStarted(t)

	r = call(t, srv.URL, "POST", "/api/v1/setup", map[string]string{"email": adminEmail, "password": adminPassword}, nil)
	wantStatus(t, r, http.StatusCreated)
}
