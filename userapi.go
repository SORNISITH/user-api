// Package userapi:
//
//	users := userapi.New(userapi.Config{Router: r, Auth: auth, DB: db.DB, Dialect: string(db.Dialect)})
//	err := users.Init()
//
// Routes: GET PUT DELETE /api/users/me  GET /api/users/:id  admin: GET /api/users  GET /api/users/:id/all  PUT DELETE /api/users/:id
// Custom: Config{Fields: []userapi.Field{{Name: "company"}}, Public: []string{"display_name"}, Admin: perms.Require("users", "manage")}
package userapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	authapi "github.com/SORNISITH/auth-api"
	dbtable "github.com/SORNISITH/db-table"
	"github.com/gin-gonic/gin"
)

// User [Public]: details of a person; email and password stay in auth-api.
type User struct {
	ID          string            `json:"id" db:"user_id,key,size=191"`
	FirstName   string            `json:"first_name" db:"first_name,size=100"`
	LastName    string            `json:"last_name" db:"last_name,size=100"`
	DisplayName string            `json:"display_name" db:"display_name,size=100"`
	Phone       string            `json:"phone" db:"phone,size=30,index"`
	Birthday    string            `json:"birthday" db:"birthday,size=10"` // "2000-12-31"
	Gender      string            `json:"gender" db:"gender,size=30"`
	Photo       string            `json:"photo" db:"photo,size=500"` // ID from file-api, "/path" or "https://..."
	Cover       string            `json:"cover" db:"cover,size=500"` // wide picture on top, like Photo
	Bio         string            `json:"bio" db:"bio,size=1000"`
	Language    string            `json:"language" db:"language,size=35"`   // "km", "en-US"
	TimeZone    string            `json:"time_zone" db:"time_zone,size=64"` // "Asia/Phnom_Penh"
	Fields      map[string]string `json:"fields"`                           // Config.Fields
	CreatedAt   int64             `json:"created_at" db:"created_at,index"` // milliseconds
	UpdatedAt   int64             `json:"updated_at" db:"updated_at"`
}

// Field [Public]: your own text field, a real column in the table.
type Field struct {
	Name     string // "company"
	Max      int    // 200 (default), letters
	Required bool   // true -> the user must fill it in
	Index    bool   // true -> faster search, Max 700 at most
}

// Frontend [Interface]: mounts the pages; public are the fields that other users see.
type Frontend interface {
	Mount(router gin.IRouter, api, login string, public []string) error
}

// Config [Public]: settings and dependencies.
type Config struct {
	Router  gin.IRouter           // r, or nil -> no routes
	Auth    authapi.Authenticator // required with Router
	DB      *sql.DB               // required
	Dialect string                // "sqlite" (default) | "postgres" | "mysql"
	Table   string                // "nz_user_details" (default)
	Prefix  string                // "/api/users" (default)
	Fields  []Field               // []userapi.Field{{Name: "company", Max: 100}}
	Public  []string              // []string{"display_name", "photo", "cover", "bio"} (default), what other users see
	Admin   gin.HandlerFunc       // perms.Require("users", "manage"), or nil -> no admin routes
	Check   func(u *User) error   // own rules, the error is shown to the user
	UI      Frontend              // userui.New(userui.Config{}), or nil -> no pages
	Logger  *slog.Logger          // slog.Default() (default)
}

// Module [Public]: saves details of users.
type Module struct {
	config  Config
	columns []string // own columns first, then Config.Fields
}

// Error [Public]: a message for the user with its HTTP status.
type Error struct {
	Status  int
	Message string
}

// Error [Public]: returns the message.
func (e *Error) Error() string { return e.Message }

// ErrNotFound [Public]: nothing is saved for this user.
var ErrNotFound error = &Error{http.StatusNotFound, "user not found"}

var (
	phone    = regexp.MustCompile(`^\+?[0-9][0-9 ().-]{4,28}$`)
	language = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
	timeZone = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+)*$`)
	photo    = regexp.MustCompile(`^([A-Za-z0-9_-]+|https://[^\s"'<>\\]+|/([^\s"'<>\\/][^\s"'<>\\]*)?)$`)
)

// New [Public]: creates the module.
func New(config Config) *Module {
	if config.Dialect == "" {
		config.Dialect = "sqlite"
	}
	if config.Table == "" {
		config.Table = "nz_user_details"
	}
	if config.Prefix == "" {
		config.Prefix = "/api/users"
	}
	if config.Public == nil {
		config.Public = []string{"display_name", "photo", "cover", "bio"}
	}
	if config.Logger == nil {
		config.Logger = slog.Default()
	}
	config.Fields = slices.Clone(config.Fields)
	for i := range config.Fields {
		if config.Fields[i].Max == 0 {
			config.Fields[i].Max = 200
		}
	}
	return &Module{config: config}
}

// Init [Public]: creates the table or adds missing columns, and mounts the routes.
func (m *Module) Init() error {
	c := m.config
	if c.DB == nil || c.Router != nil && c.Auth == nil {
		return errors.New("user-api: DB is required, and Auth with Router")
	}
	columns, err := dbtable.Columns(User{})
	if err != nil {
		return fmt.Errorf("user-api: %w", err)
	}
	extra := make([]dbtable.Column, 0, len(c.Fields))
	for _, f := range c.Fields {
		extra = append(extra, dbtable.Column{Name: f.Name, Size: f.Max, Index: f.Index})
	}
	m.columns = nil
	for _, column := range append(columns, extra...) {
		m.columns = append(m.columns, column.Name)
	}
	for _, name := range c.Public {
		if name == "user_id" || !slices.Contains(m.columns, name) {
			return fmt.Errorf("user-api: Public has an unknown field %q", name)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := dbtable.Sync(ctx, c.DB, c.Dialect, c.Table, User{}, extra...); err != nil {
		return fmt.Errorf("user-api: %w", err)
	}
	if c.Router == nil {
		return nil
	}
	r := c.Router.Group(c.Prefix, c.Auth.RequireAuth())
	r.GET("/me", m.handleMe)
	r.PUT("/me", m.handleSaveMe)
	r.DELETE("/me", m.handleDeleteMe)
	r.GET("/:id", m.handlePublic)
	if c.Admin != nil {
		r.GET("", c.Admin, m.handleList)
		r.GET("/:id/all", c.Admin, m.handleGet)
		r.PUT("/:id", c.Admin, m.handleSave)
		r.DELETE("/:id", c.Admin, m.handleDelete)
	}
	if c.UI != nil {
		login := "/login"
		if auth, ok := c.Auth.(*authapi.Module); ok {
			login = auth.Routes.LoginPage
		}
		return c.UI.Mount(c.Router, c.Prefix, login, c.Public)
	}
	return nil
}

// Get [Public]: returns all details of a user, or ErrNotFound.
func (m *Module) Get(ctx context.Context, id string) (User, error) {
	users, err := m.read(ctx, m.config.DB, "WHERE user_id = ?", clean(id))
	if err == nil && len(users) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return User{}, err
	}
	return users[0], nil
}

// Update [Public]: changes the details of a user, the first time it creates them; changes at the same time wait for each other.
func (m *Module) Update(ctx context.Context, id string, change func(u *User) error) (User, error) {
	return m.update(ctx, id, func(u *User) error {
		if err := change(u); err != nil {
			return err
		}
		return m.check(u)
	})
}

// Ensure [Public]: creates empty details when there are none, for authapi.Config{OnLogin}.
func (m *Module) Ensure(ctx context.Context, id string) error {
	if _, err := m.Get(ctx, id); !errors.Is(err, ErrNotFound) {
		return err
	}
	_, err := m.update(ctx, id, func(*User) error { return nil })
	return err
}

// Delete [Public]: deletes the details of a user, for authapi.Config{OnDelete}; the login stays.
func (m *Module) Delete(ctx context.Context, id string) error {
	_, err := m.config.DB.ExecContext(ctx, m.sql("DELETE FROM {t} WHERE user_id = ?"), id)
	return err
}

// List [Public]: finds users by name or phone, newest first; page starts at 1.
func (m *Module) List(ctx context.Context, search string, page, limit int) ([]User, error) {
	where, args := "", []any{}
	if search = clean(search); search != "" {
		like := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.ToLower(search)) + "%"
		where = "WHERE LOWER(display_name) LIKE ? ESCAPE '!' OR LOWER(first_name) LIKE ? ESCAPE '!' OR LOWER(last_name) LIKE ? ESCAPE '!' OR phone LIKE ? ESCAPE '!' OR user_id = ?"
		args = append(args, like, like, like, like, search)
	}
	limit = min(max(limit, 1), 100)
	page = min(max(page, 1), 1_000_000)
	return m.read(ctx, m.config.DB, where+" ORDER BY created_at DESC, user_id LIMIT ? OFFSET ?", append(args, limit, (page-1)*limit)...)
}

// PublicView [Public]: returns only the fields that other users can see.
func (m *Module) PublicView(u User) map[string]string {
	view, values := map[string]string{"id": u.ID}, m.values(&u)
	for i, column := range m.columns {
		if slices.Contains(m.config.Public, column) {
			view[column] = fmt.Sprint(values[i])
		}
	}
	return view
}

// update [Private]: locks the row of the user, changes it and saves it.
func (m *Module) update(ctx context.Context, id string, change func(u *User) error) (User, error) {
	if id == "" {
		return User{}, errors.New("user-api: the ID of the user is required")
	}
	tx, err := m.config.DB.BeginTx(ctx, nil)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback()
	// Writing first locks the row, so two changes at the same time do not lose one.
	lock := "INSERT INTO {t} (user_id, created_at) VALUES (?, ?) ON CONFLICT (user_id) DO UPDATE SET user_id = EXCLUDED.user_id"
	if m.config.Dialect == "mysql" {
		lock = "INSERT INTO {t} (user_id, created_at) VALUES (?, ?) ON DUPLICATE KEY UPDATE user_id = user_id"
	}
	now := time.Now().UnixMilli()
	if _, err := tx.ExecContext(ctx, m.sql(lock), id, now); err != nil {
		return User{}, err
	}
	users, err := m.read(ctx, tx, "WHERE user_id = ?", id)
	if err != nil {
		return User{}, err
	}
	if len(users) != 1 {
		return User{}, fmt.Errorf("user-api: %d rows for one user", len(users))
	}
	u, created := users[0], users[0].CreatedAt
	if err := change(&u); err != nil {
		return User{}, err
	}
	u.ID, u.CreatedAt, u.UpdatedAt = id, created, now
	if _, err := tx.ExecContext(ctx, m.sql("UPDATE {t} SET "+strings.Join(m.quoted()[1:], " = ?, ")+" = ? WHERE user_id = ?"), append(m.values(&u)[1:], id)...); err != nil {
		return User{}, err
	}
	return u, tx.Commit()
}

// quoted [Private]: returns the columns for SQL, so a field can have a name like "order".
func (m *Module) quoted() []string {
	mark, quoted := `"`, slices.Clone(m.columns)
	if m.config.Dialect == "mysql" {
		mark = "`"
	}
	for i := range quoted {
		quoted[i] = mark + quoted[i] + mark
	}
	return quoted
}

// values [Private]: returns the values in the order of the columns.
func (m *Module) values(u *User) []any {
	values := []any{u.ID, u.FirstName, u.LastName, u.DisplayName, u.Phone, u.Birthday, u.Gender, u.Photo, u.Cover, u.Bio, u.Language, u.TimeZone, u.CreatedAt, u.UpdatedAt}
	for _, f := range m.config.Fields {
		values = append(values, u.Fields[f.Name])
	}
	return values
}

// database [Private]: the database or a transaction.
type database interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// read [Private]: reads users.
func (m *Module) read(ctx context.Context, db database, where string, args ...any) ([]User, error) {
	rows, err := db.QueryContext(ctx, m.sql("SELECT "+strings.Join(m.quoted(), ", ")+" FROM {t} "+where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	users := []User{}
	for rows.Next() {
		u, own := User{Fields: map[string]string{}}, make([]string, len(m.config.Fields))
		into := []any{&u.ID, &u.FirstName, &u.LastName, &u.DisplayName, &u.Phone, &u.Birthday, &u.Gender, &u.Photo, &u.Cover, &u.Bio, &u.Language, &u.TimeZone, &u.CreatedAt, &u.UpdatedAt}
		for i := range own {
			into = append(into, &own[i])
		}
		if err := rows.Scan(into...); err != nil {
			return nil, err
		}
		for i, f := range m.config.Fields {
			u.Fields[f.Name] = own[i]
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// clean [Private]: removes spaces around the text and letters that databases refuse.
func clean(text string) string {
	return strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(text, ""), "\x00", ""))
}

// check [Private]: cleans and checks the details.
func (m *Module) check(u *User) error {
	refuse := func(format string, args ...any) error {
		return &Error{http.StatusBadRequest, fmt.Sprintf(format, args...)}
	}
	for _, f := range []struct {
		name string
		text *string
		max  int
	}{
		{"first_name", &u.FirstName, 100}, {"last_name", &u.LastName, 100}, {"display_name", &u.DisplayName, 100}, {"phone", &u.Phone, 30}, {"birthday", &u.Birthday, 10},
		{"gender", &u.Gender, 30}, {"photo", &u.Photo, 500}, {"cover", &u.Cover, 500}, {"bio", &u.Bio, 1000}, {"language", &u.Language, 35}, {"time_zone", &u.TimeZone, 64},
	} {
		if *f.text = clean(*f.text); len([]rune(*f.text)) > f.max {
			return refuse("%s: %d characters at most", f.name, f.max)
		}
	}
	for name := range u.Fields {
		if !slices.ContainsFunc(m.config.Fields, func(f Field) bool { return f.Name == name }) {
			return refuse("unknown field %q", name)
		}
	}
	own := map[string]string{}
	for _, f := range m.config.Fields {
		text := clean(u.Fields[f.Name])
		if text == "" && f.Required {
			return refuse("%s is required", f.Name)
		}
		if len([]rune(text)) > f.Max {
			return refuse("%s: %d characters at most", f.Name, f.Max)
		}
		own[f.Name] = text
	}
	u.Fields = own
	if u.Birthday != "" {
		day, err := time.Parse(time.DateOnly, u.Birthday)
		if err != nil || day.Year() < 1900 || day.After(time.Now().Add(24*time.Hour)) {
			return refuse("birthday: use a real day like 2000-12-31")
		}
	}
	for _, f := range []struct {
		text    string
		pattern *regexp.Regexp
		message string
	}{
		{u.Phone, phone, "phone: use numbers like +855 12 345 678"},
		{u.Language, language, "language: use a code like km or en-US"},
		{u.TimeZone, timeZone, "time_zone: use a name like Asia/Phnom_Penh"},
		{u.Photo, photo, "photo: use a file ID, a /path or an https:// address"},
		{u.Cover, photo, "cover: use a file ID, a /path or an https:// address"},
	} {
		if f.text != "" && !f.pattern.MatchString(f.text) {
			return refuse("%s", f.message)
		}
	}
	if m.config.Check != nil {
		if err := m.config.Check(u); err != nil {
			return refuse("%s", err)
		}
	}
	return nil
}

// sql [Private]: sets the table name and the placeholders of the database.
func (m *Module) sql(query string) string {
	query = strings.ReplaceAll(query, "{t}", m.config.Table)
	if m.config.Dialect != "postgres" {
		return query
	}
	for n := 1; strings.Contains(query, "?"); n++ {
		query = strings.Replace(query, "?", "$"+strconv.Itoa(n), 1)
	}
	return query
}

// answer [Private]: writes the value, or the error.
func (m *Module) answer(c *gin.Context, value any, err error) {
	c.Header("Cache-Control", "no-store")
	var refused *Error
	switch {
	case errors.As(err, &refused):
		c.JSON(refused.Status, gin.H{"error": refused.Message})
	case err != nil:
		m.config.Logger.Error("user-api: "+c.Request.Method, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "something went wrong, try again"})
	case value == nil:
		c.Status(http.StatusNoContent)
	default:
		c.JSON(http.StatusOK, value)
	}
}

// me [Private]: returns the ID of the signed-in user, or answers 401.
func (m *Module) me(c *gin.Context) (string, bool) {
	user, ok := m.config.Auth.CurrentUser(c)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"authenticated": false})
	}
	return user.ID, ok
}

// save [Private]: changes only the fields that are in the JSON body.
func (m *Module) save(c *gin.Context, id string) {
	var body json.RawMessage
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON body"})
		return
	}
	u, err := m.Update(c.Request.Context(), id, func(u *User) error {
		own := u.Fields
		if err := json.Unmarshal(body, u); err != nil {
			return &Error{http.StatusBadRequest, "invalid JSON body"}
		}
		if u.Fields == nil {
			u.Fields = own
		}
		return nil
	})
	m.answer(c, u, err)
}

// handleMe [Route]: GET /api/users/me
func (m *Module) handleMe(c *gin.Context) {
	if id, ok := m.me(c); ok {
		u, err := m.Get(c.Request.Context(), id)
		if errors.Is(err, ErrNotFound) {
			u, err = User{ID: id, Fields: map[string]string{}}, nil
			for _, f := range m.config.Fields {
				u.Fields[f.Name] = ""
			}
		}
		m.answer(c, u, err)
	}
}

// handleSaveMe [Route]: PUT /api/users/me
func (m *Module) handleSaveMe(c *gin.Context) {
	if id, ok := m.me(c); ok {
		m.save(c, id)
	}
}

// handleDeleteMe [Route]: DELETE /api/users/me
func (m *Module) handleDeleteMe(c *gin.Context) {
	if id, ok := m.me(c); ok {
		m.answer(c, nil, m.Delete(c.Request.Context(), id))
	}
}

// handlePublic [Route]: GET /api/users/:id
func (m *Module) handlePublic(c *gin.Context) {
	u, err := m.Get(c.Request.Context(), c.Param("id"))
	m.answer(c, m.PublicView(u), err)
}

// handleList [Route]: GET /api/users?q=sok&page=1&limit=50
func (m *Module) handleList(c *gin.Context) {
	page, _ := strconv.Atoi(c.Query("page"))
	limit, err := strconv.Atoi(c.Query("limit"))
	if err != nil {
		limit = 50
	}
	users, err := m.List(c.Request.Context(), c.Query("q"), page, limit)
	m.answer(c, users, err)
}

// handleGet [Route]: GET /api/users/:id/all
func (m *Module) handleGet(c *gin.Context) {
	u, err := m.Get(c.Request.Context(), c.Param("id"))
	m.answer(c, u, err)
}

// handleSave [Route]: PUT /api/users/:id
func (m *Module) handleSave(c *gin.Context) {
	if _, err := m.Get(c.Request.Context(), c.Param("id")); err != nil {
		m.answer(c, nil, err)
		return
	}
	m.save(c, c.Param("id"))
}

// handleDelete [Route]: DELETE /api/users/:id
func (m *Module) handleDelete(c *gin.Context) {
	m.answer(c, nil, m.Delete(c.Request.Context(), c.Param("id")))
}
