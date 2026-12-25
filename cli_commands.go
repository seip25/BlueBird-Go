package bluebird

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/seip25/bluebird-go/auth"
	"github.com/seip25/bluebird-go/db"
	"github.com/seip25/bluebird-go/hash"
	"github.com/seip25/bluebird-go/jobs"
	"github.com/seip25/bluebird-go/model"
	"github.com/seip25/bluebird-go/validate"
)

// admin2FATable keeps the second factor of the /admin panel (package admin).
const admin2FATable = "bb_admin_2fa"

func (a *App) conn() *db.DB {
	if a.DB != nil {
		return a.DB
	}
	return db.Default()
}

// userModel finds the registered model of the accounts.
func userModel() (*model.Meta, error) {
	for _, m := range model.Registered() {
		if m.Table == "users" && m.Field("email") != nil {
			return m, nil
		}
	}
	return nil, errors.New("there is no registered model with table \"users\" and a column \"email\" (see make:auth)")
}

func (a *App) registerAccountCommands() {
	a.Command("user:create", "Create a user: user:create <email> [--name N] [--role admin] [--password-stdin] (default: random password)", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("user:create", flag.ContinueOnError)
		name := fs.String("name", "", "name (default: the first part of the email)")
		role := fs.String("role", "", "role (default: the one of the model)")
		stdin := fs.Bool("password-stdin", false, "read the password from the standard input")
		pos, err := parseMixed(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 || !strings.Contains(pos[0], "@") {
			return errors.New("usage: user:create <email> [--name N] [--role admin] [--password-stdin]")
		}
		email := strings.ToLower(strings.TrimSpace(pos[0]))
		password, generated, err := readPassword(*stdin)
		if err != nil {
			return err
		}
		if *name == "" {
			*name, _, _ = strings.Cut(email, "@")
		}
		if err := a.createUser(ctx, email, *name, *role, password); err != nil {
			return err
		}
		fmt.Printf("User %s created.\n", email)
		if generated {
			fmt.Println("Password (shown only once):", password)
		}
		return nil
	})
	a.Command("user:password", "Change the password of a user and close its sessions: user:password <email> [--password-stdin]", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("user:password", flag.ContinueOnError)
		stdin := fs.Bool("password-stdin", false, "read the password from the standard input")
		pos, err := parseMixed(fs, args)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			return errors.New("usage: user:password <email> [--password-stdin]")
		}
		password, generated, err := readPassword(*stdin)
		if err != nil {
			return err
		}
		if err := a.setUserPassword(ctx, pos[0], password); err != nil {
			return err
		}
		fmt.Println("Password changed; its sessions were closed.")
		if generated {
			fmt.Println("Password (shown only once):", password)
		}
		return nil
	})
	a.Command("2fa:reset", "Turn off the 2FA of a user who lost the phone and the recovery codes: 2fa:reset <email>", func(ctx context.Context, args []string) error {
		if len(args) != 1 {
			return errors.New("usage: 2fa:reset <email>")
		}
		if err := a.reset2FA(ctx, args[0]); err != nil {
			return err
		}
		fmt.Println("2FA turned off and sessions closed. Ask the user to enable it again.")
		return nil
	})
}

// parseMixed accepts flags before and after the positional arguments.
func parseMixed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos, args = append(pos, args[0]), args[1:]
	}
}

// readPassword never takes the password from the arguments: they are visible
// in the list of processes and stay in the history of the shell.
func readPassword(stdin bool) (password string, generated bool, err error) {
	if !stdin {
		b := make([]byte, 9)
		if _, err := rand.Read(b); err != nil {
			return "", false, err
		}
		return "Bb1-" + hex.EncodeToString(b), true, nil
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", false, err
	}
	password = strings.TrimRight(line, "\r\n")
	in := struct {
		Password string `json:"password" validate:"required,password"`
	}{password}
	return password, false, validate.Struct(&in, "en")
}

func (a *App) createUser(ctx context.Context, email, name, role, password string) error {
	meta, err := userModel()
	if err != nil {
		return err
	}
	d := a.conn()
	ctx = db.WithDB(ctx, d)
	if _, _, err := findUser(ctx, d, meta, email); err == nil {
		return fmt.Errorf("there is already a user with the email %s", email)
	} else if !errors.Is(err, errNoUser) {
		return err
	}
	v := reflect.New(meta.Type)
	for col, val := range map[string]string{"email": email, "name": name, "password": password, "role": role} {
		if val == "" {
			continue
		}
		f := meta.Field(col)
		if f == nil {
			if col == "name" {
				continue
			}
			return fmt.Errorf("the model %s has no column %q", meta.Name, col)
		}
		if col == "password" && !f.Hash {
			return fmt.Errorf("the column password of %s is not hashed: add hash to its db tag", meta.Name)
		}
		fv := v.Elem().FieldByIndex(f.Index)
		if fv.Kind() != reflect.String {
			return fmt.Errorf("the column %q of %s is not a string", col, meta.Name)
		}
		fv.SetString(val)
	}
	return model.CreateAny(ctx, v.Interface())
}

var errNoUser = errors.New("there is no user with that email")

// findUser returns the primary key as stored and as the id of the sessions.
func findUser(ctx context.Context, d *db.DB, meta *model.Meta, email string) (pk any, uid int64, err error) {
	row, err := d.First(ctx, "SELECT "+d.Quote(meta.PK.Column)+" AS id FROM "+d.Quote(meta.Table)+" WHERE LOWER("+d.Quote("email")+") = ?", strings.ToLower(strings.TrimSpace(email)))
	if errors.Is(err, db.ErrNotFound) {
		return nil, 0, errNoUser
	}
	if err != nil {
		return nil, 0, err
	}
	uid, _ = row["id"].(int64)
	return row["id"], uid, nil
}

func (a *App) setUserPassword(ctx context.Context, email, password string) error {
	meta, err := userModel()
	if err != nil {
		return err
	}
	f := meta.Field("password")
	if f == nil || !f.Hash {
		return fmt.Errorf("the model %s has no hashed column password", meta.Name)
	}
	d := a.conn()
	pk, uid, err := findUser(ctx, d, meta, email)
	if err != nil {
		return err
	}
	hashed, err := hash.Make(password)
	if err != nil {
		return err
	}
	if _, err := d.Exec(ctx, "UPDATE "+d.Quote(meta.Table)+" SET "+d.Quote("password")+" = ? WHERE "+d.Quote(meta.PK.Column)+" = ?", hashed, pk); err != nil {
		return err
	}
	return revokeStored(uid)
}

func (a *App) reset2FA(ctx context.Context, email string) error {
	meta, err := userModel()
	if err != nil {
		return err
	}
	d := a.conn()
	pk, uid, err := findUser(ctx, d, meta, email)
	if err != nil {
		return err
	}
	var sets []string
	var args []any
	for _, c := range []struct {
		col string
		val any
	}{{"totp_enabled", false}, {"totp_secret", ""}, {"totp_last_step", 0}, {"recovery_codes", ""}} {
		if meta.Field(c.col) != nil {
			sets = append(sets, d.Quote(c.col)+" = ?")
			args = append(args, c.val)
		}
	}
	if len(sets) > 0 {
		if _, err := d.Exec(ctx, "UPDATE "+d.Quote(meta.Table)+" SET "+strings.Join(sets, ", ")+" WHERE "+d.Quote(meta.PK.Column)+" = ?", append(args, pk)...); err != nil {
			return err
		}
	}
	inAdmin, err := a.hasTable(ctx, admin2FATable)
	if err != nil {
		return err
	}
	if inAdmin {
		if _, err := d.Exec(ctx, "DELETE FROM "+admin2FATable+" WHERE user_id = ?", uid); err != nil {
			return err
		}
	} else if len(sets) == 0 {
		return errors.New("this app has no 2FA to reset")
	}
	return revokeStored(uid)
}

// revokeStored closes the sessions of a user from another process: only the
// database store reaches the running server.
func revokeStored(uid int64) error {
	if uid == 0 {
		return errors.New("saved, but the id of the user is not a number: its open sessions could not be closed")
	}
	return auth.RevokeUser(uid)
}

func (a *App) hasTable(ctx context.Context, name string) (bool, error) {
	d := a.conn()
	q := "SELECT COUNT(*) FROM information_schema.tables WHERE table_name = ? AND table_schema = "
	switch d.Dialect() {
	case db.SQLite:
		q = "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?"
	case db.Postgres:
		q += "current_schema()"
	default:
		q += "DATABASE()"
	}
	var n int64
	err := d.Value(ctx, &n, q, name)
	return n > 0, err
}

// hasColumn is needed because SQLite reads an unknown "column" as a text.
func (a *App) hasColumn(ctx context.Context, table, column string) (bool, error) {
	d := a.conn()
	q := "SELECT COUNT(*) FROM information_schema.columns WHERE table_name = ? AND column_name = ? AND table_schema = "
	switch d.Dialect() {
	case db.SQLite:
		q = "SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?"
	case db.Postgres:
		q += "current_schema()"
	default:
		q += "DATABASE()"
	}
	var n int64
	err := d.Value(ctx, &n, q, table, column)
	return n > 0, err
}

// resealColumns seals again the values of the given "table.column" (by default
// the 2FA secrets of the users and of the admin panel).
func (a *App) resealColumns(ctx context.Context, targets []string) (int, error) {
	explicit := len(targets) > 0
	if !explicit {
		targets = []string{"users.totp_secret", admin2FATable + ".totp_secret"}
	}
	d, total := a.conn(), 0
	for _, t := range targets {
		table, column, ok := strings.Cut(t, ".")
		if !ok || table == "" || column == "" {
			return total, fmt.Errorf("%q: use table.column", t)
		}
		exists, err := a.hasColumn(ctx, table, column)
		if err != nil {
			return total, err
		}
		if !exists {
			if explicit {
				return total, fmt.Errorf("%s does not exist", t)
			}
			continue // a model or a panel without 2FA
		}
		col := d.Quote(column)
		rows, err := d.Query(ctx, "SELECT DISTINCT "+col+" AS sealed FROM "+d.Quote(table)+" WHERE "+col+" IS NOT NULL AND "+col+" <> ''")
		if err != nil {
			return total, err
		}
		for _, r := range rows {
			old := fmt.Sprint(r["sealed"])
			fresh, changed, err := auth.Reseal(old)
			if err != nil {
				return total, fmt.Errorf("%s: a value cannot be opened with APP_KEY nor APP_PREVIOUS_KEYS: %w", t, err)
			}
			if !changed {
				continue
			}
			// By value: if the user changes the secret meanwhile, the new one wins.
			if _, err := d.Exec(ctx, "UPDATE "+d.Quote(table)+" SET "+col+" = ? WHERE "+col+" = ?", fresh, old); err != nil {
				return total, err
			}
			total++
		}
	}
	return total, nil
}

func (a *App) registerJobCommands() {
	a.Command("jobs:list", "List the background jobs (--status failed|pending|running|done, --limit 50)", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("jobs:list", flag.ContinueOnError)
		status := fs.String("status", "", "only the jobs with this status")
		limit := fs.Int("limit", 50, "maximum number of jobs")
		if err := fs.Parse(args); err != nil {
			return err
		}
		q := jobs.New(a.conn())
		stats, err := q.Stats(ctx)
		if err != nil {
			return err
		}
		list, err := q.List(ctx, *status, *limit)
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 2, 3, ' ', 0)
		fmt.Fprintln(w, "ID\tNAME\tSTATUS\tATTEMPTS\tRUN AT\tERROR")
		for _, j := range list {
			msg := []rune(strings.Join(strings.Fields(j.LastError), " "))
			if len(msg) > 80 {
				msg = append(msg[:79], '…')
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%d/%d\t%s\t%s\n", j.ID, j.Name, j.Status, j.Attempts, j.MaxAttempts, j.RunAt.Local().Format("2006-01-02 15:04:05"), string(msg))
		}
		if err := w.Flush(); err != nil {
			return err
		}
		fmt.Printf("\n%d pending, %d running, %d done, %d failed\n", stats.Pending, stats.Running, stats.Done, stats.Failed)
		return nil
	})
	a.Command("jobs:retry", "Run failed jobs again: jobs:retry <id…> | --all [--name send-mail]", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("jobs:retry", flag.ContinueOnError)
		all := fs.Bool("all", false, "every failed job")
		name := fs.String("name", "", "with --all: only the jobs with this name")
		ids, err := parseMixed(fs, args)
		if err != nil {
			return err
		}
		if *all == (len(ids) > 0) {
			return errors.New("usage: jobs:retry <id…> | --all [--name send-mail]")
		}
		q := jobs.New(a.conn())
		if *all {
			n, err := q.RetryFailed(ctx, *name)
			if err == nil {
				fmt.Printf("%d job(s) back in the queue.\n", n)
			}
			return err
		}
		for _, id := range ids {
			if err := q.Retry(ctx, id); err != nil {
				return fmt.Errorf("%s: %w", id, err)
			}
			fmt.Println(id, "back in the queue.")
		}
		return nil
	})
	a.Command("jobs:prune", "Delete the finished jobs older than --age (default 168h; --failed deletes the failed ones instead)", func(ctx context.Context, args []string) error {
		fs := flag.NewFlagSet("jobs:prune", flag.ContinueOnError)
		age := fs.Duration("age", 7*24*time.Hour, "minimum age")
		failed := fs.Bool("failed", false, "delete the failed jobs instead of the finished ones")
		if err := fs.Parse(args); err != nil {
			return err
		}
		q := jobs.New(a.conn())
		prune := q.Prune
		if *failed {
			prune = q.PruneFailed
		}
		n, err := prune(ctx, *age)
		if err == nil {
			fmt.Printf("%d job(s) deleted.\n", n)
		}
		return err
	})
}
