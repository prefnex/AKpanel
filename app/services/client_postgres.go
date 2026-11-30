package services

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PostgreSQL for hosting accounts. Databases and roles are named <account>_<suffix>. Each
// account also has a hidden role <account>__panel that is a member of all its roles: it
// owns databases created without a user and is what Adminer signs in with (its password
// is rotated on every sign-in and expires after a day). CONNECT is revoked from PUBLIC on
// every account database, so accounts cannot reach each other's data.

const pgGrantsPath = "/etc/akpanel/pg_grants.json"

var pgIdentRe = regexp.MustCompile(`^[a-z0-9_]{1,63}$`)

// PGDatabase is one database of the account.
type PGDatabase struct {
	Name   string    `json:"name"`
	Owner  string    `json:"owner"`
	SizeMB float64   `json:"size_mb"`
	Users  []PGGrant `json:"users"`
}

// PGGrant is a user's access to a database.
type PGGrant struct {
	User   string `json:"user"`
	Access string `json:"access"` // owner | all | rw | read
}

// PGUser is one login role of the account.
type PGUser struct {
	Name      string   `json:"name"`
	Databases []string `json:"databases"`
}

// PGOverview is the account's PostgreSQL state.
type PGOverview struct {
	Installed bool         `json:"installed"`
	Databases []PGDatabase `json:"databases"`
	Users     []PGUser     `json:"users"`
	Adminer   bool         `json:"adminer"`
}

var pgMu sync.Mutex

func pgPanelRole(account string) string { return account + "__panel" }

func pgName(account, suffix, what string) (string, error) {
	suffix = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(suffix)), account+"_")
	name := account + "_" + suffix
	if suffix == "" || strings.HasPrefix(suffix, "_") || !pgIdentRe.MatchString(name) {
		return "", fmt.Errorf("%s names use a–z, 0–9 and _ only, 63 characters at most including %s_", what, account)
	}
	return name, nil
}

func pgOwns(account, name string) bool {
	return pgIdentRe.MatchString(name) && strings.HasPrefix(name, account+"_") && name != pgPanelRole(account)
}

func readPGGrants() map[string]map[string]string {
	m := map[string]map[string]string{}
	if b, err := os.ReadFile(pgGrantsPath); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func writePGGrants(m map[string]map[string]string) {
	b, _ := json.MarshalIndent(m, "", "  ")
	_ = os.WriteFile(pgGrantsPath, b, 0600)
}

func requirePostgres() error {
	if !PostgresInstalled() {
		return fmt.Errorf("PostgreSQL is not installed on this server")
	}
	return nil
}

// ensurePGPanelRole creates the account's hidden panel role.
func ensurePGPanelRole(account string) error {
	role := pgPanelRole(account)
	out, err := pgExec("postgres", fmt.Sprintf("SELECT 1 FROM pg_roles WHERE rolname = %s", pgLiteral(role)))
	if err != nil {
		return err
	}
	if out != "1" {
		if _, err := pgExec("postgres", fmt.Sprintf("CREATE ROLE %s NOLOGIN", pgIdent(role))); err != nil {
			return err
		}
	}
	// Adminer opens the server overview through the shared "postgres" database (it lists
	// only the account's databases; names in pg_database are visible to every role anyway).
	_, err = pgExec("postgres", fmt.Sprintf("GRANT CONNECT ON DATABASE postgres TO %s", pgIdent(role)))
	return err
}

// PostgresOverview lists the account's databases and users.
func (c *ClientService) PostgresOverview(account string) (*PGOverview, error) {
	ov := &PGOverview{Databases: []PGDatabase{}, Users: []PGUser{}}
	if !PostgresInstalled() {
		return ov, nil
	}
	ov.Installed = true
	_, err := os.Stat(adminerRoot + "/index.php")
	ov.Adminer = err == nil
	like := pgLiteral(strings.ReplaceAll(account, "_", `\_`) + `\_%`)
	out, err := pgExec("postgres", "SELECT d.datname, r.rolname, pg_database_size(d.datname) FROM pg_database d JOIN pg_roles r ON r.oid = d.datdba WHERE d.datname LIKE "+like+" ORDER BY 1")
	if err != nil {
		return nil, err
	}
	grants := readPGGrants()
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 3 {
			continue
		}
		size, _ := strconv.ParseFloat(f[2], 64)
		db := PGDatabase{Name: f[0], Owner: f[1], SizeMB: float64(int(size/1048576*10)) / 10, Users: []PGGrant{}}
		if f[1] != pgPanelRole(account) {
			db.Users = append(db.Users, PGGrant{User: f[1], Access: "owner"})
		}
		for u, access := range grants[f[0]] {
			if u != f[1] {
				db.Users = append(db.Users, PGGrant{User: u, Access: access})
			}
		}
		sort.Slice(db.Users, func(i, j int) bool { return db.Users[i].User < db.Users[j].User })
		ov.Databases = append(ov.Databases, db)
	}
	out, err = pgExec("postgres", "SELECT rolname FROM pg_roles WHERE rolcanlogin AND rolname LIKE "+like+" ORDER BY 1")
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Split(out, "\n") {
		if !pgOwns(account, name) {
			continue
		}
		u := PGUser{Name: name, Databases: []string{}}
		for _, d := range ov.Databases {
			for _, g := range d.Users {
				if g.User == name {
					u.Databases = append(u.Databases, d.Name)
				}
			}
		}
		ov.Users = append(ov.Users, u)
	}
	return ov, nil
}

// accountDatabaseCount counts databases on every engine (one plan limit covers them all).
func accountDatabaseCount(account string) int {
	n := 0
	if ov, err := MySQLAccountOverview(account); err == nil {
		n += len(ov.Databases)
	}
	if PostgresInstalled() {
		like := pgLiteral(strings.ReplaceAll(account, "_", `\_`) + `\_%`)
		if out, err := pgExec("postgres", "SELECT count(*) FROM pg_database WHERE datname LIKE "+like); err == nil {
			c, _ := strconv.Atoi(out)
			n += c
		}
	}
	if MongoInstalled() {
		if dbs, err := mongoAccountDatabases(account); err == nil {
			n += len(dbs)
		}
	}
	return n
}

// CreatePostgresDatabase creates <account>_<suffix>, owned by a new or existing user of the
// account (or by the panel role when no user is given).
func (c *ClientService) CreatePostgresDatabase(account, suffix, userSuffix, password string) (string, error) {
	if err := requirePostgres(); err != nil {
		return "", err
	}
	pgMu.Lock()
	defer pgMu.Unlock()
	db, err := pgName(account, suffix, "database")
	if err != nil {
		return "", err
	}
	if err := CheckCountLimit(account, "databases", accountDatabaseCount(account)); err != nil {
		return "", err
	}
	if err := ensurePGPanelRole(account); err != nil {
		return "", err
	}
	owner := pgPanelRole(account)
	if strings.TrimSpace(userSuffix) != "" {
		u, err := pgName(account, userSuffix, "user")
		if err != nil {
			return "", err
		}
		if exists, _ := pgExec("postgres", "SELECT 1 FROM pg_roles WHERE rolname = "+pgLiteral(u)); exists != "1" {
			if err := createPGRole(account, u, password); err != nil {
				return "", err
			}
		}
		owner = u
	}
	if _, err := pgExec("postgres", fmt.Sprintf("CREATE DATABASE %s OWNER %s ENCODING 'UTF8' TEMPLATE template0", pgIdent(db), pgIdent(owner))); err != nil {
		return "", err
	}
	_, _ = pgExec("postgres", fmt.Sprintf("REVOKE ALL ON DATABASE %s FROM PUBLIC", pgIdent(db)))
	// The owner role owns the public schema too, so it can create tables (PostgreSQL 15+).
	_, _ = pgExec(db, fmt.Sprintf("ALTER SCHEMA public OWNER TO %s", pgIdent(owner)))
	return db, nil
}

func createPGRole(account, role, password string) error {
	if len(password) < 8 {
		return fmt.Errorf("the password needs at least 8 characters")
	}
	if _, err := pgExec("postgres", fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD %s", pgIdent(role), pgLiteral(password))); err != nil {
		return err
	}
	if err := ensurePGPanelRole(account); err != nil {
		return err
	}
	_, err := pgExec("postgres", fmt.Sprintf("GRANT %s TO %s", pgIdent(role), pgIdent(pgPanelRole(account))))
	return err
}

// CreatePostgresUser creates a login role of the account.
func (c *ClientService) CreatePostgresUser(account, suffix, password string) (string, error) {
	if err := requirePostgres(); err != nil {
		return "", err
	}
	pgMu.Lock()
	defer pgMu.Unlock()
	u, err := pgName(account, suffix, "user")
	if err != nil {
		return "", err
	}
	if exists, _ := pgExec("postgres", "SELECT 1 FROM pg_roles WHERE rolname = "+pgLiteral(u)); exists == "1" {
		return "", fmt.Errorf("user %s already exists", u)
	}
	return u, createPGRole(account, u, password)
}

// SetPostgresPassword changes a user's password.
func (c *ClientService) SetPostgresPassword(account, user, password string) error {
	if !pgOwns(account, user) {
		return fmt.Errorf("%s is not a user of this account", user)
	}
	if len(password) < 8 {
		return fmt.Errorf("the password needs at least 8 characters")
	}
	_, err := pgExec("postgres", fmt.Sprintf("ALTER ROLE %s PASSWORD %s", pgIdent(user), pgLiteral(password)))
	return err
}

func pgDBOwner(db string) string {
	out, _ := pgExec("postgres", "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = "+pgLiteral(db))
	return out
}

// GrantPostgres gives a user access to a database: all, rw (read/write data) or read.
func (c *ClientService) GrantPostgres(account, user, db, access string) error {
	if !pgOwns(account, user) || !pgOwns(account, db) {
		return fmt.Errorf("both the user and the database must belong to this account")
	}
	owner := pgDBOwner(db)
	if owner == "" {
		return fmt.Errorf("database %s does not exist", db)
	}
	if owner == user {
		return fmt.Errorf("%s owns %s and already has full access", user, db)
	}
	pgMu.Lock()
	defer pgMu.Unlock()
	_ = revokePG(db, owner, user)
	tables, seqs, dbPriv, schema := "", "", "", ""
	switch access {
	case "all":
		dbPriv, schema, tables, seqs = "ALL PRIVILEGES", "ALL", "ALL", "ALL"
	case "rw":
		dbPriv, schema, tables, seqs = "CONNECT, TEMPORARY", "USAGE", "SELECT, INSERT, UPDATE, DELETE", "USAGE, SELECT, UPDATE"
	case "read":
		dbPriv, schema, tables, seqs = "CONNECT", "USAGE", "SELECT", "SELECT"
	default:
		return fmt.Errorf("access must be all, rw or read")
	}
	u := pgIdent(user)
	stmts := []string{
		fmt.Sprintf("GRANT %s ON SCHEMA public TO %s", schema, u),
		fmt.Sprintf("GRANT %s ON ALL TABLES IN SCHEMA public TO %s", tables, u),
		fmt.Sprintf("GRANT %s ON ALL SEQUENCES IN SCHEMA public TO %s", seqs, u),
		fmt.Sprintf("ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public GRANT %s ON TABLES TO %s", pgIdent(owner), tables, u),
		fmt.Sprintf("ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public GRANT %s ON SEQUENCES TO %s", pgIdent(owner), seqs, u),
	}
	if _, err := pgExec("postgres", fmt.Sprintf("GRANT %s ON DATABASE %s TO %s", dbPriv, pgIdent(db), u)); err != nil {
		return err
	}
	if _, err := pgExec(db, strings.Join(stmts, "; ")); err != nil {
		return err
	}
	g := readPGGrants()
	if g[db] == nil {
		g[db] = map[string]string{}
	}
	g[db][user] = access
	writePGGrants(g)
	return nil
}

func revokePG(db, owner, user string) error {
	u := pgIdent(user)
	_, _ = pgExec(db, strings.Join([]string{
		fmt.Sprintf("REVOKE ALL ON ALL TABLES IN SCHEMA public FROM %s", u),
		fmt.Sprintf("REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM %s", u),
		fmt.Sprintf("REVOKE ALL ON SCHEMA public FROM %s", u),
		fmt.Sprintf("ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public REVOKE ALL ON TABLES FROM %s", pgIdent(owner), u),
		fmt.Sprintf("ALTER DEFAULT PRIVILEGES FOR ROLE %s IN SCHEMA public REVOKE ALL ON SEQUENCES FROM %s", pgIdent(owner), u),
	}, "; "))
	_, err := pgExec("postgres", fmt.Sprintf("REVOKE ALL ON DATABASE %s FROM %s", pgIdent(db), u))
	g := readPGGrants()
	if g[db] != nil {
		delete(g[db], user)
		writePGGrants(g)
	}
	return err
}

// RevokePostgres removes a user's access to a database.
func (c *ClientService) RevokePostgres(account, user, db string) error {
	if !pgOwns(account, user) || !pgOwns(account, db) {
		return fmt.Errorf("both the user and the database must belong to this account")
	}
	pgMu.Lock()
	defer pgMu.Unlock()
	owner := pgDBOwner(db)
	if owner == user {
		return fmt.Errorf("%s owns %s; delete the database or the user instead", user, db)
	}
	return revokePG(db, owner, user)
}

// DeletePostgresDatabase drops a database (disconnecting its sessions).
func (c *ClientService) DeletePostgresDatabase(account, db string) error {
	if !pgOwns(account, db) {
		return fmt.Errorf("%s is not a database of this account", db)
	}
	pgMu.Lock()
	defer pgMu.Unlock()
	if _, err := pgExec("postgres", fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", pgIdent(db))); err != nil {
		return err
	}
	g := readPGGrants()
	delete(g, db)
	writePGGrants(g)
	return nil
}

// DeletePostgresUser drops a user; what it owns passes to the account's panel role.
func (c *ClientService) DeletePostgresUser(account, user string) error {
	if !pgOwns(account, user) {
		return fmt.Errorf("%s is not a user of this account", user)
	}
	ov, err := c.PostgresOverview(account)
	if err != nil {
		return err
	}
	pgMu.Lock()
	defer pgMu.Unlock()
	panel := pgIdent(pgPanelRole(account))
	for _, d := range ov.Databases {
		if d.Owner == user {
			_, _ = pgExec("postgres", fmt.Sprintf("ALTER DATABASE %s OWNER TO %s", pgIdent(d.Name), panel))
		}
		_, _ = pgExec(d.Name, fmt.Sprintf("REASSIGN OWNED BY %s TO %s; DROP OWNED BY %s", pgIdent(user), panel, pgIdent(user)))
	}
	_, _ = pgExec("postgres", fmt.Sprintf("DROP OWNED BY %s", pgIdent(user)))
	if _, err := pgExec("postgres", fmt.Sprintf("DROP ROLE IF EXISTS %s", pgIdent(user))); err != nil {
		return err
	}
	g := readPGGrants()
	for db := range g {
		delete(g[db], user)
	}
	writePGGrants(g)
	return nil
}

// PostgresAdminerURL signs the account into Adminer with its panel role.
func (c *ClientService) PostgresAdminerURL(account, db string) (string, error) {
	if err := requirePostgres(); err != nil {
		return "", err
	}
	if db != "" && !pgOwns(account, db) {
		return "", fmt.Errorf("%s is not a database of this account", db)
	}
	if err := ensurePGPanelRole(account); err != nil {
		return "", err
	}
	pass := randomHex(18)
	until := time.Now().Add(24 * time.Hour).UTC().Format("2006-01-02 15:04:05+00")
	if _, err := pgExec("postgres", fmt.Sprintf("ALTER ROLE %s LOGIN PASSWORD %s VALID UNTIL %s", pgIdent(pgPanelRole(account)), pgLiteral(pass), pgLiteral(until))); err != nil {
		return "", err
	}
	if db == "" {
		if ov, err := c.PostgresOverview(account); err == nil && len(ov.Databases) > 0 {
			db = ov.Databases[0].Name
		}
	}
	return AdminerSSO("pgsql", pgPanelRole(account), pass, db)
}

// DropAccountPostgres removes every database and role of an account (account deletion).
func DropAccountPostgres(account string) {
	if !PostgresInstalled() {
		return
	}
	c := GetClientService()
	if ov, err := c.PostgresOverview(account); err == nil {
		for _, d := range ov.Databases {
			_ = c.DeletePostgresDatabase(account, d.Name)
		}
		for _, u := range ov.Users {
			_ = c.DeletePostgresUser(account, u.Name)
		}
	}
	_, _ = pgExec("postgres", fmt.Sprintf("DROP ROLE IF EXISTS %s", pgIdent(pgPanelRole(account))))
}
