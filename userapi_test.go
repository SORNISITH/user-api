package userapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	authapi "github.com/SORNISITH/auth-api"
	dbconnector "github.com/SORNISITH/db-connector"
	"github.com/gin-gonic/gin"
)

type headerAuth struct{}

func (headerAuth) CurrentUser(c *gin.Context) (authapi.User, bool) {
	id := c.GetHeader("X-User")
	return authapi.User{ID: id}, id != ""
}
func (headerAuth) InjectUser() gin.HandlerFunc { return func(*gin.Context) {} }
func (a headerAuth) RequireAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, ok := a.CurrentUser(c); !ok {
			c.AbortWithStatus(http.StatusUnauthorized)
		}
	}
}

func TestUsers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	eachDatabase(t, func(t *testing.T, db *sql.DB, dialect, table string) {
		ctx := context.Background()
		config := Config{Auth: headerAuth{}, DB: db, Dialect: dialect, Table: table}
		if err := New(config).Init(); err != nil {
			t.Fatal(err)
		}
		if _, err := New(config).Update(ctx, "old", func(*User) error { return nil }); err == nil {
			t.Error("Update works before Init")
		}
		before := New(config)
		if err := before.Init(); err != nil {
			t.Fatal(err)
		}
		if _, err := before.Update(ctx, "old", func(u *User) error { u.FirstName = "Old"; return nil }); err != nil {
			t.Fatal(err)
		}

		// The next version of the app has two more fields.
		r := gin.New()
		config.Router, config.Fields = r, []Field{{Name: "order", Max: 5}, {Name: "company", Required: true, Index: true}}
		config.Admin = func(c *gin.Context) {
			if c.GetHeader("X-User") != "boss" {
				c.AbortWithStatus(http.StatusForbidden)
			}
		}
		config.Check = func(u *User) error {
			if u.Gender == "robot" {
				return errors.New("no robots")
			}
			return nil
		}
		m := New(config)
		if err := m.Init(); err != nil {
			t.Fatal(err)
		}
		if u, err := m.Get(ctx, "old"); err != nil || u.FirstName != "Old" || u.Fields["company"] != "" {
			t.Fatalf("old user after a new field: %+v %v", u, err)
		}
		do := func(user, method, path, body string, status int) (u User, all []User, text string) {
			t.Helper()
			q := httptest.NewRequest(method, "/api/users"+path, strings.NewReader(body))
			q.Header.Set("X-User", user)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, q)
			if w.Code != status {
				t.Fatalf("%s %s %s: %d %s", method, path, body, w.Code, w.Body)
			}
			text = w.Body.String()
			_ = json.Unmarshal(w.Body.Bytes(), &u)
			_ = json.Unmarshal(w.Body.Bytes(), &all)
			return u, all, text
		}
		do("", "GET", "/me", "", 401)
		if u, _, _ := do("a", "GET", "/me", "", 200); u.ID != "a" || u.CreatedAt != 0 {
			t.Errorf("new user: %+v", u)
		}
		do("a", "GET", "/a", "", 404)
		do("a", "PUT", "/me", `{"first_name":"Sok"}`, 400) // company is required
		do("a", "GET", "/a", "", 404)
		do("a", "PUT", "/me", `{"id":"b","created_at":5,"first_name":" Sok ","display_name":"សុខ","phone":"+855 12 345 678","birthday":"2000-02-29","photo":"ABC123","bio":"100% _me_","language":"km","time_zone":"Asia/Phnom_Penh","fields":{"company":"NZ","order":"5"}}`, 200)
		u, _, _ := do("a", "PUT", "/me", `{"last_name":"Dara","fields":{"order":"6"}}`, 200)
		if saved, err := m.Get(ctx, "a"); err != nil || fmt.Sprint(saved) != fmt.Sprint(u) {
			t.Errorf("answer %+v, saved %+v %v", u, saved, err)
		}
		if u.ID != "a" || u.FirstName != "Sok" || u.LastName != "Dara" || u.DisplayName != "សុខ" || u.CreatedAt < 1e12 || u.Fields["company"] != "NZ" || u.Fields["order"] != "6" {
			t.Errorf("a small change lost something: %+v", u)
		}
		if u, _, _ := do("a", "PUT", "/me", `{"fields":null}`, 200); u.Fields["company"] != "NZ" {
			t.Error("null deleted the own fields")
		}
		for _, wrong := range []string{`{"phone":"call me"}`, `{"birthday":"2001-02-29"}`, `{"birthday":"2999-01-01"}`, `{"photo":"javascript:alert(1)"}`, `{"photo":"//evil.example"}`, `{"language":"<b>"}`, `{"time_zone":"../etc"}`, `{"gender":"robot"}`, `{"fields":{"x":"y"}}`, `{"fields":{"order":"123456"}}`, `{"fields":{"company":" "}}`, `{"first_name":5}`, `[]`, `{`, `{"bio":"` + strings.Repeat("ក", 1001) + `"}`} {
			do("a", "PUT", "/me", wrong, 400)
		}
		if again, _ := m.Get(ctx, "a"); again.Phone != "+855 12 345 678" || again.Birthday != "2000-02-29" {
			t.Errorf("a refused change was saved: %+v", again)
		}

		_, _, view := do("b", "GET", "/a", "", 200)
		if view != `{"bio":"100% _me_","cover":"","display_name":"សុខ","id":"a","photo":"ABC123"}` {
			t.Error("others see: ", view)
		}
		for _, admin := range [][2]string{{"GET", ""}, {"GET", "/a/all"}, {"PUT", "/a"}, {"DELETE", "/a"}} {
			do("b", admin[0], admin[1], `{}`, 403)
		}
		if err := m.Ensure(ctx, "new"); err != nil {
			t.Fatal(err)
		}
		if err := m.Ensure(ctx, "a"); err != nil {
			t.Fatal(err)
		}
		for search, want := range map[string]int{"": 3, "sok": 1, "%E1%9E%9F%E1%9E%BB%E1%9E%81": 1, "345": 1, "old": 1, "%25": 0, "nobody": 0} {
			if _, all, _ := do("boss", "GET", "?q="+search, "", 200); len(all) != want {
				t.Errorf("search %q: %d users, want %d", search, len(all), want)
			}
		}
		if _, all, _ := do("boss", "GET", "?limit=1&page=2", "", 200); len(all) != 1 {
			t.Error("page 2: ", all)
		}
		do("boss", "PUT", "/nobody", `{"fields":{"company":"x"}}`, 404)
		do("boss", "PUT", "/a", `{"gender":"male"}`, 200)
		if u, _, _ := do("boss", "GET", "/a/all", "", 200); u.Gender != "male" || u.Phone == "" {
			t.Errorf("%+v", u)
		}

		// Two tabs save different fields of a new user.
		var wg sync.WaitGroup
		for i := range 12 {
			wg.Go(func() {
				if _, err := m.Update(ctx, "c", func(u *User) error {
					u.Fields["company"] = "x"
					u.Bio += string(rune('a' + i))
					return nil
				}); err != nil {
					t.Error("at the same time: ", err)
				}
			})
		}
		wg.Wait()
		if u, _ := m.Get(ctx, "c"); len(u.Bio) != 12 {
			t.Errorf("changes were lost: %q", u.Bio)
		}
		do("a", "DELETE", "/me", "", 204)
		do("boss", "DELETE", "/c", "", 204)
		do("boss", "GET", "/a/all", "", 404)
		do("boss", "GET", "/old/all", "", 200)
	})
}

func TestWrongConfig(t *testing.T) {
	db, err := dbconnector.Open(context.Background(), dbconnector.Config{Dialect: "sqlite", DSN: filepath.Join(t.TempDir(), "x.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for name, config := range map[string]Config{
		"no database": {}, "no auth": {DB: db.DB, Router: gin.New()}, "table": {DB: db.DB, Table: "a b"}, "public": {DB: db.DB, Public: []string{"password"}},
		"same name": {DB: db.DB, Fields: []Field{{Name: "phone"}}}, "field name": {DB: db.DB, Fields: []Field{{Name: "My field"}}},
	} {
		if New(config).Init() == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func eachDatabase(t *testing.T, test func(t *testing.T, db *sql.DB, dialect, table string)) {
	for name, dsn := range map[string]string{
		"sqlite":   filepath.Join(t.TempDir(), "test.db"),
		"postgres": env("DB_TEST_POSTGRES_DSN", "postgres://nzshare:nzshare@127.0.0.1:5432/nzshare?sslmode=disable"),
		"mysql":    env("DB_TEST_MYSQL_DSN", "nzshare:nzshare@tcp(127.0.0.1:3306)/nzshare?parseTime=true"),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			db, err := dbconnector.Open(ctx, dbconnector.Config{Dialect: dbconnector.Dialect(name), DSN: dsn})
			if err != nil {
				if name == "sqlite" {
					t.Fatal(err)
				}
				t.Skip("no server: ", err)
			}
			table := fmt.Sprintf("nz_test_%d", time.Now().UnixNano()%1e10)
			t.Cleanup(func() {
				if _, err := db.DB.Exec("DROP TABLE IF EXISTS " + table); err != nil {
					t.Error(err)
				}
				db.Close()
			})
			test(t, db.DB, name, table)
		})
	}
}

func env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
