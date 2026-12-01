package users

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

type fakeStore struct {
	users    map[uuid.UUID]*store.User
	order    []uuid.UUID
	sessions map[uuid.UUID]int
	lastArg  store.ListAdminUsersParams
}

func newFakeStore() *fakeStore {
	return &fakeStore{users: map[uuid.UUID]*store.User{}, sessions: map[uuid.UUID]int{}}
}

func (f *fakeStore) add(email string, admin bool, status string) uuid.UUID {
	id := uuid.New()
	f.users[id] = &store.User{
		ID: id, Email: email, IsAdmin: admin, Status: status,
		CreatedAt: pgtype.Timestamptz{Time: time.Now().Add(-time.Duration(len(f.order)) * time.Hour), Valid: true},
	}
	f.order = append(f.order, id)
	f.sessions[id] = 2
	return id
}

func (f *fakeStore) ListAdminUsers(_ context.Context, a store.ListAdminUsersParams) ([]store.ListAdminUsersRow, error) {
	f.lastArg = a
	var out []store.ListAdminUsersRow
	for _, id := range f.order {
		u := f.users[id]
		if a.Q.Valid && !strings.Contains(u.Email, a.Q.String) {
			continue
		}
		if a.Status.Valid && u.Status != a.Status.String {
			continue
		}
		out = append(out, store.ListAdminUsersRow{
			ID: u.ID, Email: u.Email, IsAdmin: u.IsAdmin, Status: u.Status, CreatedAt: u.CreatedAt,
		})
	}
	if len(out) > int(a.RowLimit) {
		out = out[:a.RowLimit]
	}
	return out, nil
}

func (f *fakeStore) GetUserByID(_ context.Context, id uuid.UUID) (store.User, error) {
	u, ok := f.users[id]
	if !ok {
		return store.User{}, pgx.ErrNoRows
	}
	return *u, nil
}

func (f *fakeStore) CountActiveAdmins(context.Context) (int64, error) {
	var n int64
	for _, u := range f.users {
		if u.IsAdmin && u.Status == statusActive {
			n++
		}
	}
	return n, nil
}

func (f *fakeStore) UpdateUserAccess(_ context.Context, a store.UpdateUserAccessParams) (store.User, error) {
	u, ok := f.users[a.ID]
	if !ok {
		return store.User{}, pgx.ErrNoRows
	}
	if a.IsAdmin.Valid {
		u.IsAdmin = a.IsAdmin.Bool
	}
	if a.Status.Valid {
		u.Status = a.Status.String
	}
	return *u, nil
}

func (f *fakeStore) DeleteUserSessions(_ context.Context, id uuid.UUID) error {
	f.sessions[id] = 0
	return nil
}

// serve mounts the handler with `as` as the logged-in user (nil = anonymous).
func serve(f *fakeStore, as *auth.User, method, target, body string) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if as != nil {
				req = req.WithContext(auth.WithUser(req.Context(), as))
			}
			next.ServeHTTP(w, req)
		})
	})
	(&Handler{Store: f}).Routes(r)
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func admin(id uuid.UUID) *auth.User { return &auth.User{ID: id, IsAdmin: true} }

func TestAuthorization(t *testing.T) {
	f := newFakeStore()
	target := f.add("a@x.vn", false, statusActive)
	if rec := serve(f, nil, "GET", "/admin/users", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous list = %d", rec.Code)
	}
	member := &auth.User{ID: uuid.New()}
	if rec := serve(f, member, "GET", "/admin/users", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin list = %d", rec.Code)
	}
	if rec := serve(f, member, "PATCH", "/admin/users/"+target.String(), `{"isAdmin":true}`); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin patch = %d", rec.Code)
	}
}

func TestNoDeleteEndpoint(t *testing.T) {
	f := newFakeStore()
	id := f.add("a@x.vn", false, statusActive)
	me := f.add("me@x.vn", true, statusActive)
	if rec := serve(f, admin(me), "DELETE", "/admin/users/"+id.String(), ""); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("delete = %d, want 405", rec.Code)
	}
}

func TestListFiltersAndPaging(t *testing.T) {
	f := newFakeStore()
	me := f.add("me@x.vn", true, statusActive)
	f.add("b@x.vn", false, statusDisabled)
	f.add("c@x.vn", false, statusActive)

	rec := serve(f, admin(me), "GET", "/admin/users?limit=2", "")
	var resp listResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || rec.Code != 200 {
		t.Fatalf("list = %d %v", rec.Code, err)
	}
	if len(resp.Items) != 2 || resp.NextCursor == nil {
		t.Fatalf("items=%d cursor=%v", len(resp.Items), resp.NextCursor)
	}
	if rec = serve(f, admin(me), "GET", "/admin/users?cursor="+*resp.NextCursor, ""); rec.Code != 200 || !f.lastArg.CursorTs.Valid {
		t.Fatalf("cursor page = %d valid=%v", rec.Code, f.lastArg.CursorTs.Valid)
	}

	rec = serve(f, admin(me), "GET", "/admin/users?status=disabled&q=b@", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if len(resp.Items) != 1 || resp.Items[0].Email != "b@x.vn" || resp.NextCursor != nil {
		t.Fatalf("filtered = %+v", resp)
	}
	for _, bad := range []string{"?status=bogus", "?cursor=!!", "?limit=0"} {
		if rec := serve(f, admin(me), "GET", "/admin/users"+bad, ""); rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d", bad, rec.Code)
		}
	}
}

func TestPromoteDemote(t *testing.T) {
	f := newFakeStore()
	me := f.add("me@x.vn", true, statusActive)
	other := f.add("o@x.vn", false, statusActive)
	if rec := serve(f, admin(me), "PATCH", "/admin/users/"+other.String(), `{"isAdmin":true}`); rec.Code != 200 || !f.users[other].IsAdmin {
		t.Fatalf("promote = %d", rec.Code)
	}
	if rec := serve(f, admin(me), "PATCH", "/admin/users/"+other.String(), `{"isAdmin":false}`); rec.Code != 200 || f.users[other].IsAdmin {
		t.Fatalf("demote = %d", rec.Code)
	}
}

func TestDisableKillsSessionsAndReenable(t *testing.T) {
	f := newFakeStore()
	me := f.add("me@x.vn", true, statusActive)
	other := f.add("o@x.vn", false, statusActive)
	if rec := serve(f, admin(me), "PATCH", "/admin/users/"+other.String(), `{"status":"disabled"}`); rec.Code != 200 {
		t.Fatalf("disable = %d", rec.Code)
	}
	if f.users[other].Status != statusDisabled || f.sessions[other] != 0 {
		t.Fatalf("status=%s sessions=%d", f.users[other].Status, f.sessions[other])
	}
	if rec := serve(f, admin(me), "PATCH", "/admin/users/"+other.String(), `{"status":"active"}`); rec.Code != 200 || f.users[other].Status != statusActive {
		t.Fatalf("re-enable = %d", rec.Code)
	}
}

func TestGuards(t *testing.T) {
	f := newFakeStore()
	me := f.add("me@x.vn", true, statusActive)
	last := f.add("last@x.vn", true, statusActive)
	other := f.add("o@x.vn", false, statusActive)

	// an admin editing themselves
	if rec := serve(f, admin(me), "PATCH", "/admin/users/"+me.String(), `{"isAdmin":false}`); rec.Code != http.StatusConflict {
		t.Fatalf("self edit = %d", rec.Code)
	}
	// demoting / disabling one of two admins is fine, the other is then last
	if rec := serve(f, admin(me), "PATCH", "/admin/users/"+last.String(), `{"status":"disabled"}`); rec.Code != 200 {
		t.Fatalf("disable second admin = %d", rec.Code)
	}
	// a non-admin (the only other admin is disabled) cannot be the actor here,
	// so exercise the guard with a third admin acting on the only active one
	third := &auth.User{ID: uuid.New(), IsAdmin: true}
	if rec := serve(f, third, "PATCH", "/admin/users/"+me.String(), `{"isAdmin":false}`); rec.Code != http.StatusConflict {
		t.Fatalf("demote last admin = %d", rec.Code)
	}
	if rec := serve(f, third, "PATCH", "/admin/users/"+me.String(), `{"status":"disabled"}`); rec.Code != http.StatusConflict {
		t.Fatalf("disable last admin = %d", rec.Code)
	}
	if !f.users[me].IsAdmin || f.users[me].Status != statusActive {
		t.Fatal("last admin was modified")
	}
	// non-admin targets are unaffected by the guard
	if rec := serve(f, third, "PATCH", "/admin/users/"+other.String(), `{"status":"disabled"}`); rec.Code != 200 {
		t.Fatalf("disable member = %d", rec.Code)
	}
}

func TestPatchValidation(t *testing.T) {
	f := newFakeStore()
	me := f.add("me@x.vn", true, statusActive)
	other := f.add("o@x.vn", false, statusActive)
	for _, body := range []string{``, `{}`, `{"status":"deleted"}`, `{"name":"x"}`} {
		if rec := serve(f, admin(me), "PATCH", "/admin/users/"+other.String(), body); rec.Code != http.StatusBadRequest {
			t.Fatalf("body %q = %d", body, rec.Code)
		}
	}
	if rec := serve(f, admin(me), "PATCH", "/admin/users/"+uuid.NewString(), `{"isAdmin":true}`); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown id = %d", rec.Code)
	}
	if rec := serve(f, admin(me), "PATCH", "/admin/users/nope", `{"isAdmin":true}`); rec.Code != http.StatusNotFound {
		t.Fatalf("bad id = %d", rec.Code)
	}
}
