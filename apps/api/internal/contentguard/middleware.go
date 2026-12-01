package contentguard

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/audit"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

const maxStatusBody = 1 << 20

// RoleResolver returns the caller's role. ok is false for an anonymous caller.
type RoleResolver func(r *http.Request) (role Role, actorID string, ok bool)

// SessionRole resolves the role from the session user. Accounts carry no
// per-role column yet, so an admin account is super_admin and everyone else
// is a learner; swap the resolver when roles are stored.
func SessionRole(r *http.Request) (Role, string, bool) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		return "", "", false
	}
	if u.IsAdmin {
		return RoleSuperAdmin, u.ID.String(), true
	}
	return RoleLearner, u.ID.String(), true
}

type roleKey struct{}

// RoleFrom returns the role RequireRole attached to the request context.
func RoleFrom(ctx context.Context) (Role, bool) {
	r, ok := ctx.Value(roleKey{}).(Role)
	return r, ok
}

// RequireRole answers 401 to an anonymous caller and 403 forbidden_role to a
// role outside allowed (deny by default), and passes the role on the context.
func RequireRole(resolve RoleResolver, allowed ...Role) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			role, _, ok := resolve(r)
			if !ok {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			if !in(allowed, role) {
				writeError(w, http.StatusForbidden, CodeForbiddenRole)
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), roleKey{}, role)))
		})
	}
}

// PublishGuard applies CheckWrite to the JSON body's status on writes. The
// body is restored for the handler. Run it after RequireRole.
func PublishGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxStatusBody))
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request")
			return
		}
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw), r.Body))
		var in struct {
			Status string `json:"status"`
		}
		_ = json.Unmarshal(raw, &in)
		role, _ := RoleFrom(r.Context())
		if err := CheckWrite(role, in.Status); err != nil {
			writeError(w, http.StatusForbidden, CodeForbiddenRole)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// describeDenied names the refused request for its denied audit row.
func describeDenied(resolve RoleResolver) audit.Describe {
	return func(r *http.Request) audit.Entry {
		role, actor, _ := resolve(r)
		resource := "content"
		if rest, ok := strings.CutPrefix(r.URL.Path, "/api/content-admin/"); ok && rest != "" {
			resource, _, _ = strings.Cut(rest, "/")
		}
		return audit.Entry{
			ActorID:      actor,
			Action:       strings.ToLower(r.Method),
			ResourceType: resource,
			ResourceID:   chi.URLParam(r, "id"),
			Detail:       map[string]any{"role": string(role)},
		}
	}
}

// Guard is the content-admin middleware chain: a denied audit row on every
// 403, then RequireRole for the author roles, then the publish guard.
func Guard(db audit.Execer, resolve RoleResolver, onErr func(context.Context, error)) func(http.Handler) http.Handler {
	deny := audit.DeniedOnForbidden(db, describeDenied(resolve), onErr)
	require := RequireRole(resolve, AuthorRoles...)
	return func(next http.Handler) http.Handler {
		return deny(require(PublishGuard(next)))
	}
}

// Register mounts /content-admin on the /api sub-router behind Guard. The
// collections add their routes to the returned router.
func Register(r chi.Router, d *app.Deps) chi.Router {
	var sub chi.Router
	r.Route("/content-admin", func(c chi.Router) {
		var db audit.Execer
		if d.DB != nil {
			db = d.DB
		}
		c.Use(Guard(db, SessionRole, func(ctx context.Context, err error) {
			d.Logger.ErrorContext(ctx, "audit denied content-admin request", "err", err)
		}))
		sub = c
	})
	return sub
}

func writeError(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}
