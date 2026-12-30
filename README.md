# user-api: Details of users

**[Example](https://sornisith.github.io/example/user-api)**

Saves name, phone, birthday, photo and your own fields for each user. Email and password stay in `auth-api`. The table is made at the start, and new fields become new columns. Works with SQLite, PostgreSQL and MySQL.

## Configuration

```go
users := userapi.New(userapi.Config{Router: r, Auth: auth, DB: db.DB, Dialect: string(db.Dialect), Admin: perms.Require("users", "manage")})
err := users.Init()
```

### Config

| Field | Type | Default |
| --- | --- | --- |
| `DB` | `*sql.DB` | required |
| `Router` | `gin.IRouter` | none = no routes |
| `Auth` | `authapi.Authenticator` | required with `Router` |
| `Dialect` | `string` | `"sqlite"`, `"postgres"`, `"mysql"` |
| `Table` | `string` | `"nz_user_details"` |
| `Prefix` | `string` | `"/api/users"` |
| `Fields` | `[]userapi.Field` | none; your own text fields |
| `Public` | `[]string` | `display_name`, `photo`, `cover`, `bio`: what other signed-in users see |
| `Admin` | `gin.HandlerFunc` | none = no admin routes |
| `Check` | `func(u *User) error` | none; the error is shown to the user |
| `UI` | `Frontend` | none; `userui.New(userui.Config{})` |
| `Logger` | `*slog.Logger` | `slog.Default()` |

| `Field` | Type | Default |
| --- | --- | --- |
| `Name` | `string` | required: a-z, 0-9 and `_` |
| `Max` | `int` | `200` letters |
| `Required` | `bool` | `false` |
| `Index` | `bool` | `false`; faster for your own SQL |

## Custom

```go
userapi.Config{
	Fields: []userapi.Field{{Name: "company", Max: 100}, {Name: "student_id", Required: true}}, // add a line later: new column
	Public: []string{"display_name", "photo", "company"},
	Check: func(u *userapi.User) error {
		if u.Phone == "" {
			return errors.New("phone is required")
		}
		return nil
	},
}
```

With `auth-api`: an empty row at the first login, so the admin list shows everybody, and no details left after an account is deleted.

```go
authapi.Config{
	OnLogin:  func(c *gin.Context, user authapi.User) { _ = users.Ensure(c.Request.Context(), user.ID) },
	OnDelete: func(ctx context.Context, user authapi.User) error { return users.Delete(ctx, user.ID) },
}
```

## API

- `userapi.New(config Config) *Module`, `(m *Module) Init() error`
- `Get(ctx, id) (User, error)`, `userapi.ErrNotFound`
- `Update(ctx, id, func(u *User) error) (User, error)`: changes or creates
- `Ensure(ctx, id) error`: creates an empty row
- `Delete(ctx, id) error`: the login stays
- `List(ctx, search, page, limit) ([]User, error)`
- `PublicView(User) map[string]string`

## Endpoints

| Method | Path | Returns |
| --- | --- | --- |
| `GET` | `/api/users/me` | own details |
| `PUT` | `/api/users/me` `{"phone": "", "fields": {"company": ""}}` | details; only the sent fields change |
| `DELETE` | `/api/users/me` | `204` |
| `GET` | `/api/users/:id` | `Public` fields |
| `GET` | `/api/users?q=sok&page=1&limit=50` | admin: search by name, phone or ID |
| `GET` | `/api/users/:id/all` | admin: all details |
| `PUT` | `/api/users/:id` | admin: details |
| `DELETE` | `/api/users/:id` | admin: `204` |

Fields: `first_name` `last_name` `display_name` `phone` `birthday` `gender` `photo` `cover` `bio` `language` `time_zone` `fields`.

## Limits

- Users can change all their own fields: do not save rights, money or levels here.
- `phone` is not confirmed by SMS.
- No ID card numbers or bank data: they need encryption.
- A field removed from `Fields` stays in the table with its data.
