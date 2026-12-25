package api

import (
	"net/http"

	"github.com/biganashvili/toggler/internal/access"
	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/flags"
)

var errRole = apperr.Forbidden("your role doesn't let you do this here; ask an admin")

// require is requireUser, then 403 unless the user's role, if they have a
// custom one, grants p for the project and environment in the path. Every
// write a member can make goes through it or requireEverywhere, or checks
// for itself (reviews, whose place is in the change request). A test holds
// each write in the API spec to that.
func (h *Handler) require(p access.Permission, next http.HandlerFunc) http.Handler {
	return h.requireUser(func(w http.ResponseWriter, r *http.Request) {
		env := r.PathValue("env")
		if p == access.Manage {
			env = "" // renaming an environment is the project's business
		}
		if !currentUser(r).CustomRole.Allows(p, r.PathValue("project"), env) {
			h.fail(w, r, errRole)
			return
		}
		next(w, r)
	})
}

// requireEverywhere is for archiving and restoring a flag, which change what
// every environment of the project serves: Manage, and Edit in all of them.
func (h *Handler) requireEverywhere(next http.HandlerFunc) http.Handler {
	return h.require(access.Manage, func(w http.ResponseWriter, r *http.Request) {
		if role := currentUser(r).CustomRole; role != nil {
			project := r.PathValue("project")
			envs, err := h.flags.ListEnvironments(r.Context(), project)
			if err != nil {
				h.fail(w, r, err)
				return
			}
			if !role.AllowsAll(access.Edit, project, envKeys(envs.Items, false)) {
				h.fail(w, r, errRole)
				return
			}
		}
		next(w, r)
	})
}

// mayReview checks that the user's role lets them review cr. A request to
// archive or restore needs it in every protected environment, as those are
// why it needs approval; or in every one if none is protected any more.
func (h *Handler) mayReview(r *http.Request, cr flags.ChangeRequest) error {
	role := currentUser(r).CustomRole
	if role == nil {
		return nil
	}
	if cr.Environment != nil {
		if !role.Allows(access.Review, cr.Project, *cr.Environment) {
			return errRole
		}
		return nil
	}
	if role.Allows(access.Review, cr.Project, "") {
		return nil
	}
	envs, err := h.flags.ListEnvironments(r.Context(), cr.Project)
	if err != nil {
		return err
	}
	keys := envKeys(envs.Items, true)
	if len(keys) == 0 {
		keys = envKeys(envs.Items, false)
	}
	if !role.AllowsAll(access.Review, cr.Project, keys) {
		return errRole
	}
	return nil
}

func envKeys(envs []flags.Environment, onlyProtected bool) []string {
	var keys []string
	for _, e := range envs {
		if e.Protected || !onlyProtected {
			keys = append(keys, e.Key)
		}
	}
	return keys
}
