package contentguard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type fakeDB struct{ rows [][]any }

func (f *fakeDB) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	f.rows = append(f.rows, args)
	return pgconn.CommandTag{}, nil
}

func TestRoleSets(t *testing.T) {
	want := map[Role][2]bool{
		RoleLearner: {false, false}, RoleAnalyst: {false, false},
		RoleEditor: {true, false}, RolePublisher: {true, true},
		RoleGamificationAdmin: {true, true}, RoleSuperAdmin: {true, true},
		Role("nobody"): {false, false}, Role(""): {false, false},
	}
	for r, w := range want {
		if IsAuthor(r) != w[0] || CanPublish(r) != w[1] {
			t.Errorf("%q: author=%v publish=%v", r, IsAuthor(r), CanPublish(r))
		}
	}
}

func TestRuleMatrix(t *testing.T) {
	for _, c := range []Collection{CollectionTutorials, CollectionFAQs} {
		for _, r := range append(AllRoles, "nobody") {
			read := Rule(r, c, ActionRead)
			known := r != "nobody"
			if read.Allowed != known || read.PublishedOnly != (known && !IsAuthor(r)) {
				t.Errorf("%s read %s: %+v", c, r, read)
			}
			for _, a := range []Action{ActionCreate, ActionUpdate} {
				if got := Rule(r, c, a).Allowed; got != IsAuthor(r) {
					t.Errorf("%s %s %s: %v", c, a, r, got)
				}
			}
			if got := Rule(r, c, ActionDelete).Allowed; got != CanPublish(r) {
				t.Errorf("%s delete %s: %v", c, r, got)
			}
		}
	}
	if Rule(RoleSuperAdmin, "users", ActionRead).Allowed || Rule(RoleSuperAdmin, CollectionFAQs, "export").Allowed {
		t.Error("unknown collection or action must be denied")
	}
}

func TestCheckWrite(t *testing.T) {
	for _, r := range AllRoles {
		err := CheckWrite(r, "published")
		if (err == nil) != CanPublish(r) || (err != nil && err != ErrForbiddenRole) {
			t.Errorf("%s published: %v", r, err)
		}
		if CheckWrite(r, "draft") != nil {
			t.Errorf("%s draft refused", r)
		}
	}
}

func serve(role Role, ok bool, method, body string) (*httptest.ResponseRecorder, *fakeDB) {
	db := &fakeDB{}
	resolve := func(*http.Request) (Role, string, bool) { return role, "u1", ok }
	r := chi.NewRouter()
	r.Route("/api/content-admin", func(c chi.Router) {
		c.Use(Guard(db, resolve, nil))
		c.HandleFunc("/tutorials/{id}", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, "/api/content-admin/tutorials/t1", strings.NewReader(body)))
	return w, db
}

func TestGuardMiddleware(t *testing.T) {
	cases := []struct {
		name   string
		role   Role
		ok     bool
		body   string
		status int
		denied int
	}{
		{"anonymous", "", false, `{}`, 401, 0},
		{"learner", RoleLearner, true, `{}`, 403, 1},
		{"unknown role", "nobody", true, `{}`, 403, 1},
		{"editor draft", RoleEditor, true, `{"status":"draft"}`, 204, 0},
		{"editor publish", RoleEditor, true, `{"status":"published"}`, 403, 1},
		{"publisher publish", RolePublisher, true, `{"status":"published"}`, 204, 0},
		{"super admin publish", RoleSuperAdmin, true, `{"status":"published"}`, 204, 0},
	}
	for _, c := range cases {
		w, db := serve(c.role, c.ok, http.MethodPatch, c.body)
		if w.Code != c.status || len(db.rows) != c.denied {
			t.Errorf("%s: status %d rows %d", c.name, w.Code, len(db.rows))
		}
		if c.status == 403 && !strings.Contains(w.Body.String(), CodeForbiddenRole) {
			t.Errorf("%s: body %s", c.name, w.Body)
		}
	}
}
