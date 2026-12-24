package flags

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/paging"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Change request statuses (SPEC §6). There is no "approved": the approval
// that reaches the required count applies the change.
const (
	StatusPending   = "pending"
	StatusApplied   = "applied"
	StatusRejected  = "rejected"
	StatusStale     = "stale"
	StatusCancelled = "cancelled"
	StatusExpired   = "expired"
)

// Change request kinds (SPEC §2). An archive request covers both
// directions: its base and proposed values are {"archived": bool}.
const (
	KindSetValue = "set_value"
	KindArchive  = "archive"
)

// archivedState is the base and proposed value of an archive request.
type archivedState struct {
	Archived bool `json:"archived"`
}

// Review decisions.
const (
	DecisionApprove = "approve"
	DecisionReject  = "reject"
)

var statuses = []string{StatusPending, StatusApplied, StatusRejected, StatusStale, StatusCancelled, StatusExpired}

// Person is a user as a change request shows them.
type Person struct {
	ID    uuid.UUID `json:"id"`
	Email string    `json:"email"`
}

// Review is one person's decision on a change request.
type Review struct {
	By        Person    `json:"by"`
	Decision  string    `json:"decision"` // approve or reject
	Comment   string    `json:"comment"`
	CreatedAt time.Time `json:"created_at"`
}

// ChangeRequest is a change to a protected environment waiting for, or
// done with, review. Its base and proposed values are the diff.
type ChangeRequest struct {
	ID                uuid.UUID       `json:"id"`
	Kind              string          `json:"kind"`
	Project           string          `json:"project"`
	Flag              string          `json:"flag"`
	Environment       *string         `json:"environment"`
	Status            string          `json:"status"`
	Comment           string          `json:"comment"`
	BaseRevision      *int64          `json:"base_revision"`
	BaseValue         json.RawMessage `json:"base_value"`
	ProposedValue     json.RawMessage `json:"proposed_value"`
	RequiredApprovals int             `json:"required_approvals"`
	RequestedBy       Person          `json:"requested_by"`
	Reviews           []Review        `json:"reviews"`
	CreatedAt         time.Time       `json:"created_at"`
	ExpiresAt         time.Time       `json:"expires_at"`
	AppliedAt         *time.Time      `json:"applied_at"`
	AppliedBy         *Person         `json:"applied_by"`

	projectID uuid.UUID  // for audit events
	envID     *uuid.UUID // nil for archive requests
}

// ChangeRequestQuery selects one page of change requests, newest first.
type ChangeRequestQuery struct {
	paging.Query
	Status, Project, Environment string // empty for any
}

// requestValue records a pending request to set a locked value.
func (s *Service) requestValue(ctx context.Context, tx pgx.Tx, by audit.Actor, row valueRow, value json.RawMessage, comment string) (ChangeRequest, error) {
	id := uuid.Must(uuid.NewV7())
	if _, err := tx.Exec(ctx,
		`INSERT INTO change_requests (id, kind, flag_id, environment_id, requested_by_user_id, comment,
		                              base_revision, base_value, proposed_value, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, now() + $10::interval)`,
		id, KindSetValue, row.flagID, row.envID, by.UserID, comment, row.v.Revision, row.v.Value, value, s.crTTL); err != nil {
		return ChangeRequest{}, err
	}
	countStatus(ctx, StatusPending, 1)
	if err := audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
		Action: "change_request.created", TargetType: "change_request", TargetID: id,
		ProjectID: &row.projectID, EnvironmentID: &row.envID,
		Before: row.v.Value, After: value,
	}); err != nil {
		return ChangeRequest{}, err
	}
	return s.readRequest(ctx, tx, id)
}

// requestArchive records a pending request to archive or restore a locked
// flag, in a project with a protected environment.
func (s *Service) requestArchive(ctx context.Context, tx pgx.Tx, by audit.Actor, ref flagRef, c archiveChange, comment string) (ChangeRequest, error) {
	id := uuid.Must(uuid.NewV7())
	base, proposed := archivedState{ref.archived}, archivedState{c.archive}
	if _, err := tx.Exec(ctx,
		`INSERT INTO change_requests (id, kind, flag_id, requested_by_user_id, comment,
		                              base_value, proposed_value, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, now() + $8::interval)`,
		id, KindArchive, ref.flagID, by.UserID, comment, base, proposed, s.crTTL); err != nil {
		return ChangeRequest{}, err
	}
	countStatus(ctx, StatusPending, 1)
	if err := audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
		Action: "change_request.created", TargetType: "change_request", TargetID: id,
		ProjectID: &ref.projectID, Before: base, After: proposed,
	}); err != nil {
		return ChangeRequest{}, err
	}
	return s.readRequest(ctx, tx, id)
}

// GetChangeRequest returns one change request.
func (s *Service) GetChangeRequest(ctx context.Context, id uuid.UUID) (ChangeRequest, error) {
	var cr ChangeRequest
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		cr, err = s.readRequest(ctx, tx, id)
		return err
	})
	return cr, apperr.Wrap("reading change request", err)
}

// ListChangeRequests returns one page of change requests, newest first.
func (s *Service) ListChangeRequests(ctx context.Context, q ChangeRequestQuery) (paging.Page[ChangeRequest], error) {
	before, err := q.BeforeID()
	if err != nil {
		return paging.Page[ChangeRequest]{}, err
	}
	if q.Status != "" && !slices.Contains(statuses, q.Status) {
		return paging.Page[ChangeRequest]{}, apperr.BadRequest("status must be one of %v", statuses)
	}
	var items []ChangeRequest
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, requestSelect+`
			  AND ($2::uuid IS NULL OR cr.id < $2)
			  AND ($3 = '' OR cr.status = $3)
			  AND ($4 = '' OR p.key = $4)
			  AND ($5 = '' OR e.key = $5)
			ORDER BY cr.id DESC LIMIT $6`,
			s.tenant.ID, before, q.Status, q.Project, q.Environment, q.Limit+1)
		if err != nil {
			return err
		}
		if items, err = pgx.CollectRows(rows, scanRequest); err != nil {
			return err
		}
		return s.addReviews(ctx, tx, items)
	})
	if err != nil {
		return paging.Page[ChangeRequest]{}, apperr.Wrap("listing change requests", err)
	}
	return paging.Of(items, q.Query, func(cr ChangeRequest) string { return cr.ID.String() }), nil
}

// Approve records the caller's approval. The approval that reaches the
// required approvals applies the change in the same transaction, after
// checking its base is still current (PLAN A3, A4). If it isn't, the
// request goes stale and the error is a conflict.
func (s *Service) Approve(ctx context.Context, by audit.Actor, id uuid.UUID, comment string) (ChangeRequest, error) {
	var (
		cr     ChangeRequest
		stale  string
		envIDs []uuid.UUID
	)
	err := s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// Every change locks what it changes before any change request:
		// the flag row (FOR UPDATE to archive or restore, FOR SHARE with
		// the value row FOR UPDATE to set a value), then requests. So this
		// finds the request's target without locking the request first;
		// review then locks the request and checks it is pending.
		read, err := s.readRequest(ctx, tx, id)
		if err != nil {
			return err
		}
		target, err := s.lockTarget(ctx, tx, by, read)
		if err != nil {
			return err
		}
		if err := s.review(ctx, tx, by, id, DecisionApprove, comment); err != nil {
			return err
		}
		if cr, err = s.readRequest(ctx, tx, id); err != nil {
			return err
		}
		if approvals(cr) < cr.RequiredApprovals {
			return nil
		}
		if target.outdated != "" {
			stale = target.outdated
			return s.markStale(ctx, tx, by, `cr.id = $3`, id)
		}
		if envIDs, err = target.apply(); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE change_requests SET status = $3, applied_at = now(), applied_by_user_id = $2 WHERE id = $1`,
			id, by.UserID, StatusApplied); err != nil {
			return err
		}
		countStatus(ctx, StatusApplied, 1)
		var approvers []string
		for _, rv := range cr.Reviews {
			approvers = append(approvers, rv.By.Email)
		}
		if err := audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "change_request.applied", TargetType: "change_request", TargetID: id,
			ProjectID: &cr.projectID, EnvironmentID: cr.envID,
			After: map[string]any{"requested_by": cr.RequestedBy.Email, "approved_by": approvers},
		}); err != nil {
			return err
		}
		cr, err = s.readRequest(ctx, tx, id)
		return err
	})
	if err != nil {
		return ChangeRequest{}, apperr.Wrap("approving change request", err)
	}
	if stale != "" {
		return ChangeRequest{}, apperr.Conflict("%s since this request was made; it is now stale and must be made again", stale)
	}
	s.changed(ctx, envIDs)
	return cr, nil
}

// lockedTarget is what a request changes, locked: why the request's base
// is out of date (empty if it is current), and how to apply the request,
// returning the environments to refresh.
type lockedTarget struct {
	outdated string
	apply    func() ([]uuid.UUID, error)
}

// lockTarget locks what cr changes: the flag for archive, the value for
// set_value.
func (s *Service) lockTarget(ctx context.Context, tx pgx.Tx, by audit.Actor, cr ChangeRequest) (lockedTarget, error) {
	if cr.Kind == KindArchive {
		return s.lockArchiveTarget(ctx, tx, by, cr)
	}
	return s.lockValueTarget(ctx, tx, by, cr)
}

// errTargetGone is approving a request whose project was archived, which
// marked it stale; its target can no longer be found.
var errTargetGone = apperr.Conflict("this change request is %s, not pending", StatusStale)

func (s *Service) lockArchiveTarget(ctx context.Context, tx pgx.Tx, by audit.Actor, cr ChangeRequest) (lockedTarget, error) {
	ref, err := s.findFlag(ctx, tx, cr.Project, cr.Flag, true)
	if errors.Is(err, apperr.ErrNotFound) {
		return lockedTarget{}, errTargetGone
	}
	if err != nil {
		return lockedTarget{}, err
	}
	var base, proposed archivedState
	if err := json.Unmarshal(cr.BaseValue, &base); err != nil {
		return lockedTarget{}, err
	}
	if err := json.Unmarshal(cr.ProposedValue, &proposed); err != nil {
		return lockedTarget{}, err
	}
	t := lockedTarget{apply: func() ([]uuid.UUID, error) {
		_, envIDs, err := s.applyArchived(ctx, tx, by, ref, archiveChangeTo(proposed.Archived), cr.ID)
		return envIDs, err
	}}
	if ref.archived != base.Archived {
		t.outdated = "the flag was archived or restored"
	}
	return t, nil
}

func (s *Service) lockValueTarget(ctx context.Context, tx pgx.Tx, by audit.Actor, cr ChangeRequest) (lockedTarget, error) {
	row, err := s.lockValue(ctx, tx, `f.id = (SELECT flag_id FROM change_requests WHERE id = $2)
		AND e.id = (SELECT environment_id FROM change_requests WHERE id = $2)`, cr.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return lockedTarget{}, errTargetGone
	}
	if err != nil {
		return lockedTarget{}, err
	}
	t := lockedTarget{apply: func() ([]uuid.UUID, error) {
		_, err := s.applyValue(ctx, tx, by, row, cr.ProposedValue, cr.ID, "")
		return []uuid.UUID{row.envID}, err
	}}
	if row.archived || row.v.Revision != *cr.BaseRevision {
		t.outdated = "the value changed"
	}
	return t, nil
}

// Reject records the caller's rejection, which ends the request: one is
// enough (SPEC §6 [spec decision]).
func (s *Service) Reject(ctx context.Context, by audit.Actor, id uuid.UUID, comment string) (ChangeRequest, error) {
	var cr ChangeRequest
	err := s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.review(ctx, tx, by, id, DecisionReject, comment); err != nil {
			return err
		}
		return s.resolve(ctx, tx, by, id, StatusRejected, comment, &cr)
	})
	if err != nil {
		return ChangeRequest{}, apperr.Wrap("rejecting change request", err)
	}
	return cr, nil
}

// Cancel withdraws a pending request; only its requester may.
func (s *Service) Cancel(ctx context.Context, by audit.Actor, id uuid.UUID) (ChangeRequest, error) {
	var cr ChangeRequest
	err := s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		pending, err := s.lockPending(ctx, tx, id)
		if err != nil {
			return err
		}
		if pending.RequestedBy.ID != by.UserID {
			return apperr.Forbidden("only the requester can cancel a change request")
		}
		return s.resolve(ctx, tx, by, id, StatusCancelled, "", &cr)
	})
	if err != nil {
		return ChangeRequest{}, apperr.Wrap("cancelling change request", err)
	}
	return cr, nil
}

// review records a decision on a pending request by someone other than its
// requester (PLAN A3, A6: an API token counts as its owner). An approval is
// audited here; a rejection by resolve, as it ends the request.
func (s *Service) review(ctx context.Context, tx pgx.Tx, by audit.Actor, id uuid.UUID, decision, comment string) error {
	pending, err := s.lockPending(ctx, tx, id)
	if err != nil {
		return err
	}
	if pending.RequestedBy.ID == by.UserID {
		return apperr.Forbidden("requesters can't review their own change requests")
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO change_request_reviews (change_request_id, user_id, decision, comment) VALUES ($1, $2, $3, $4)`,
		id, by.UserID, decision, comment)
	if isUniqueViolation(err) {
		return apperr.Conflict("you have already reviewed this change request")
	}
	if err != nil || decision != DecisionApprove {
		return err
	}
	return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
		Action: "change_request.approved", TargetType: "change_request", TargetID: id,
		ProjectID: &pending.projectID, EnvironmentID: pending.envID, After: map[string]any{"comment": comment},
	})
}

// lockPending locks a request that is still open for review.
func (s *Service) lockPending(ctx context.Context, tx pgx.Tx, id uuid.UUID) (ChangeRequest, error) {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM change_requests WHERE id = $1 FOR UPDATE`, id); err != nil {
		return ChangeRequest{}, err
	}
	cr, err := s.readRequest(ctx, tx, id)
	if err != nil {
		return ChangeRequest{}, err
	}
	if cr.Status != StatusPending {
		return ChangeRequest{}, apperr.Conflict("this change request is %s, not pending", cr.Status)
	}
	if !cr.ExpiresAt.After(time.Now()) {
		return ChangeRequest{}, apperr.Conflict("this change request has expired")
	}
	return cr, nil
}

// resolve ends a pending request with a status, audits it with comment and
// reads it back into cr.
func (s *Service) resolve(ctx context.Context, tx pgx.Tx, by audit.Actor, id uuid.UUID, status, comment string, cr *ChangeRequest) error {
	if _, err := tx.Exec(ctx, `UPDATE change_requests SET status = $2 WHERE id = $1`, id, status); err != nil {
		return err
	}
	countStatus(ctx, status, 1)
	read, err := s.readRequest(ctx, tx, id)
	if err != nil {
		return err
	}
	*cr = read
	return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
		Action: "change_request." + status, TargetType: "change_request", TargetID: id,
		ProjectID: &read.projectID, EnvironmentID: read.envID, After: map[string]any{"comment": comment},
	})
}

// systemActor is Toggler itself, for changes no person made.
var systemActor = audit.Actor{Type: audit.ActorSystem, Display: "Toggler"}

// ExpireRequests ends every pending request past its expires_at, auditing
// each, and returns how many it expired. Several server copies may run it at
// once: the UPDATE locks each row, and a copy that waited on another re-checks
// that the row is still pending, so each request expires, and is audited,
// exactly once.
func (s *Service) ExpireRequests(ctx context.Context) (int, error) {
	n := 0
	err := s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx,
			`UPDATE change_requests cr SET status = $1 FROM flags f JOIN projects p ON p.id = f.project_id
			  WHERE f.id = cr.flag_id AND p.tenant_id = $3 AND cr.status = $2 AND cr.expires_at <= now()
			 RETURNING cr.id, f.project_id, cr.environment_id, cr.expires_at`,
			StatusExpired, StatusPending, s.tenant.ID)
		if err != nil {
			return err
		}
		type expired struct {
			id, projectID uuid.UUID
			envID         *uuid.UUID
			at            time.Time
		}
		list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (expired, error) {
			var e expired
			return e, row.Scan(&e.id, &e.projectID, &e.envID, &e.at)
		})
		if err != nil {
			return err
		}
		for _, e := range list {
			if err := audit.Record(ctx, tx, s.tenant.ID, systemActor, audit.Event{
				Action: "change_request.expired", TargetType: "change_request", TargetID: e.id,
				ProjectID: &e.projectID, EnvironmentID: e.envID, After: map[string]any{"expires_at": e.at},
			}); err != nil {
				return err
			}
		}
		n = len(list)
		countStatus(ctx, StatusExpired, n)
		return nil
	})
	if err != nil {
		return 0, apperr.Wrap("expiring change requests", err)
	}
	return n, nil
}

// ExpireRequestsEvery runs ExpireRequests every interval until ctx ends.
func (s *Service) ExpireRequestsEvery(ctx context.Context, interval time.Duration, log *slog.Logger) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		n, err := s.ExpireRequests(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			log.Error("expiring change requests failed", "err", err)
		case n > 0:
			log.Info("change requests expired", "count", n)
		}
	}
}

// markStale ends the pending requests matching cond, whose base has changed
// (PLAN A4), auditing each. cond may use $3 onwards, with args; it can name
// change_requests as cr and its flag as f.
func (s *Service) markStale(ctx context.Context, tx pgx.Tx, by audit.Actor, cond string, args ...any) error {
	rows, err := tx.Query(ctx,
		`UPDATE change_requests cr SET status = $1 FROM flags f
		  WHERE f.id = cr.flag_id AND cr.status = $2 AND `+cond+`
		 RETURNING cr.id, f.project_id, cr.environment_id`,
		append([]any{StatusStale, StatusPending}, args...)...)
	if err != nil {
		return err
	}
	type staled struct {
		ID, ProjectID uuid.UUID
		EnvID         *uuid.UUID
	}
	ended, err := pgx.CollectRows(rows, pgx.RowToStructByPos[staled])
	if err != nil {
		return err
	}
	countStatus(ctx, StatusStale, len(ended))
	for _, cr := range ended {
		if err := audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "change_request.stale", TargetType: "change_request", TargetID: cr.ID,
			ProjectID: &cr.ProjectID, EnvironmentID: cr.EnvID,
		}); err != nil {
			return err
		}
	}
	return nil
}

func approvals(cr ChangeRequest) int {
	n := 0
	for _, rv := range cr.Reviews {
		if rv.Decision == DecisionApprove {
			n++
		}
	}
	return n
}

// requestSelect reads change requests of this tenant ($1); callers add
// conditions starting with AND.
const requestSelect = `
	SELECT cr.id, cr.kind, p.key, f.key, e.key, cr.status, cr.comment,
	       cr.base_revision, cr.base_value, cr.proposed_value,
	       -- An archive request needs the most any protected environment
	       -- of its project needs (SPEC §6 [spec decision]).
	       coalesce(e.required_approvals,
	                (SELECT max(pe.required_approvals) FROM environments pe
	                  WHERE pe.project_id = p.id AND pe.protected), 1),
	       rq.id, rq.email, cr.created_at, cr.expires_at, cr.applied_at, ap.id, ap.email,
	       p.id, cr.environment_id
	  FROM change_requests cr
	  JOIN flags f         ON f.id = cr.flag_id
	  JOIN projects p      ON p.id = f.project_id
	  LEFT JOIN environments e ON e.id = cr.environment_id
	  JOIN users rq        ON rq.id = cr.requested_by_user_id
	  LEFT JOIN users ap   ON ap.id = cr.applied_by_user_id
	 WHERE p.tenant_id = $1`

func scanRequest(row pgx.CollectableRow) (ChangeRequest, error) {
	var (
		cr      ChangeRequest
		apID    *uuid.UUID
		apEmail *string
	)
	err := row.Scan(&cr.ID, &cr.Kind, &cr.Project, &cr.Flag, &cr.Environment, &cr.Status, &cr.Comment,
		&cr.BaseRevision, &cr.BaseValue, &cr.ProposedValue, &cr.RequiredApprovals,
		&cr.RequestedBy.ID, &cr.RequestedBy.Email, &cr.CreatedAt, &cr.ExpiresAt, &cr.AppliedAt, &apID, &apEmail,
		&cr.projectID, &cr.envID)
	if apID != nil {
		cr.AppliedBy = &Person{ID: *apID, Email: *apEmail}
	}
	cr.Reviews = []Review{}
	return cr, err
}

// readRequest reads one change request with its reviews.
func (s *Service) readRequest(ctx context.Context, tx pgx.Tx, id uuid.UUID) (ChangeRequest, error) {
	rows, err := tx.Query(ctx, requestSelect+` AND cr.id = $2`, s.tenant.ID, id)
	if err != nil {
		return ChangeRequest{}, err
	}
	cr, err := pgx.CollectExactlyOneRow(rows, scanRequest)
	if errors.Is(err, pgx.ErrNoRows) {
		return ChangeRequest{}, apperr.NotFound("change request")
	}
	if err != nil {
		return ChangeRequest{}, err
	}
	one := []ChangeRequest{cr}
	if err := s.addReviews(ctx, tx, one); err != nil {
		return ChangeRequest{}, err
	}
	return one[0], nil
}

// addReviews fills in the reviews of each request, oldest first.
func (s *Service) addReviews(ctx context.Context, tx pgx.Tx, crs []ChangeRequest) error {
	if len(crs) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(crs))
	at := map[uuid.UUID]int{}
	for i, cr := range crs {
		ids[i], at[cr.ID] = cr.ID, i
	}
	rows, err := tx.Query(ctx,
		`SELECT r.change_request_id, u.id, u.email, r.decision, r.comment, r.created_at
		   FROM change_request_reviews r JOIN users u ON u.id = r.user_id
		  WHERE r.change_request_id = ANY($1) ORDER BY r.created_at`, ids)
	if err != nil {
		return err
	}
	var crID uuid.UUID
	var rv Review
	_, err = pgx.ForEachRow(rows, []any{&crID, &rv.By.ID, &rv.By.Email, &rv.Decision, &rv.Comment, &rv.CreatedAt}, func() error {
		i := at[crID]
		crs[i].Reviews = append(crs[i].Reviews, rv)
		return nil
	})
	if err != nil {
		return fmt.Errorf("reading reviews: %w", err)
	}
	return nil
}
