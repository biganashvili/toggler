package e2e

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

const adminEmail, adminPassword = "admin@example.com", "correct horse battery staple"

func TestSetupCreatesTheFirstAdminOnlyOnce(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t))

	r := attemptSetup(t, srv, adminEmail)
	wantStatus(t, r, http.StatusCreated)
	if r.Body["email"] != adminEmail || r.Body["role"] != "admin" {
		t.Fatalf("created user = %s, want %s as admin", r.Raw, adminEmail)
	}

	again := attemptSetup(t, srv, "other@example.com")
	wantProblem(t, again, http.StatusConflict)
}

func TestPasswordsAreStoredAsArgon2idHashes(t *testing.T) {
	env := servertest.DefaultEnv(t)
	startWithAdmin(t, env)

	var hash string
	err := servertest.Connect(t, env["DATABASE_URL"]).QueryRow(context.Background(),
		"SELECT password_hash FROM users WHERE email = $1", adminEmail).Scan(&hash)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$") || strings.Contains(hash, adminPassword) {
		t.Fatalf("stored password = %q, want an argon2id PHC hash", hash)
	}
}

func TestExactlyOneDefaultTenantAcrossRestartsAndCopies(t *testing.T) {
	env := servertest.DefaultEnv(t)
	servertest.StartMany(t, env, 2)
	servertest.Start(t, env).Stop(t)

	rows, err := servertest.Connect(t, env["DATABASE_URL"]).Query(context.Background(), "SELECT name FROM tenants")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	if len(names) != 1 || names[0] != "default" {
		t.Fatalf("tenants = %v, want exactly [default]", names)
	}
}

func TestConcurrentSetupsCreateExactlyOneAdmin(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t))

	const n = 10
	statuses := make(chan int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body := fmt.Sprintf(`{"email":"admin%d@example.com","password":%q}`, i, adminPassword)
			resp, err := http.Post(srv.URL+"/api/v1/setup", "application/json", strings.NewReader(body))
			if err != nil {
				statuses <- 0
				return
			}
			resp.Body.Close()
			statuses <- resp.StatusCode
		}()
	}
	wg.Wait()
	close(statuses)

	created, conflicts := 0, 0
	for s := range statuses {
		switch s {
		case http.StatusCreated:
			created++
		case http.StatusConflict:
			conflicts++
		default:
			t.Errorf("unexpected status %d", s)
		}
	}
	if created != 1 || conflicts != n-1 {
		t.Fatalf("created=%d conflicts=%d, want 1 and %d", created, conflicts, n-1)
	}
}

func TestSetupRejectsInvalidInput(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t))

	cases := map[string]map[string]string{
		"bad email":      {"email": "not-an-email", "password": adminPassword},
		"short password": {"email": adminEmail, "password": "short"},
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			wantProblem(t, call(t, srv.URL, "POST", "/api/v1/setup", body, nil), http.StatusUnprocessableEntity)
		})
	}
	wantStatus(t, attemptSetup(t, srv, adminEmail), http.StatusCreated)
}

func TestSetupStatusSaysWhetherTheFirstAdminIsStillNeeded(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t))

	before := call(t, srv.URL, "GET", "/api/v1/setup", nil, nil)
	wantStatus(t, before, http.StatusOK)
	if before.Body["needed"] != true {
		t.Fatalf("before setup GET /setup = %s, want needed true", before.Raw)
	}

	wantStatus(t, attemptSetup(t, srv, adminEmail), http.StatusCreated)

	after := call(t, srv.URL, "GET", "/api/v1/setup", nil, nil)
	wantStatus(t, after, http.StatusOK)
	if after.Body["needed"] != false {
		t.Fatalf("after setup GET /setup = %s, want needed false", after.Raw)
	}
}
