package services

import (
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
)

// Client MySQL management, cPanel style: databases and database users are separate things.
// A database can exist without a user, a user can reach several databases, and each grant
// carries its own privileges. MariaDB itself is the source of truth (schemata, mysql.user,
// mysql.db), so nothing here can drift from what the server actually allows.
//
// Every database and user is named <account>_<suffix>. Users exist twice — @localhost
// (socket) and @127.0.0.1 (TCP, phpMyAdmin) — and are always changed together. The account's
// own MySQL user (named like the account, used for phpMyAdmin sign-on) is not listed.

// DBPrivileges are the grantable privileges, in display order, with their mysql.db column.
var DBPrivileges = []struct{ Name, Column string }{
	{"SELECT", "Select_priv"}, {"INSERT", "Insert_priv"}, {"UPDATE", "Update_priv"}, {"DELETE", "Delete_priv"},
	{"CREATE", "Create_priv"}, {"DROP", "Drop_priv"}, {"ALTER", "Alter_priv"}, {"INDEX", "Index_priv"},
	{"REFERENCES", "References_priv"}, {"CREATE TEMPORARY TABLES", "Create_tmp_table_priv"},
	{"LOCK TABLES", "Lock_tables_priv"}, {"EXECUTE", "Execute_priv"}, {"CREATE VIEW", "Create_view_priv"},
	{"SHOW VIEW", "Show_view_priv"}, {"CREATE ROUTINE", "Create_routine_priv"},
	{"ALTER ROUTINE", "Alter_routine_priv"}, {"EVENT", "Event_priv"}, {"TRIGGER", "Trigger_priv"},
}

var dbHosts = []string{"localhost", "127.0.0.1"}

// AccountDBHosts are the hosts an account's database users are created for: this server,
// plus the web servers of a high-availability group when this server holds the group's
// databases (so the sites on every member reach them over the private network).
func AccountDBHosts() []string {
	out := append([]string{}, dbHosts...)
	if b, err := os.ReadFile(haDBClientsPath); err == nil {
		for _, l := range strings.Fields(string(b)) {
			if net.ParseIP(l) != nil {
				out = append(out, l)
			}
		}
	}
	return out
}

// ClientDBGrant is one user's access to one database.
type ClientDBGrant struct {
	User       string   `json:"user"`
	Database   string   `json:"database"`
	Privileges []string `json:"privileges"`
	All        bool     `json:"all"`
}

// ClientDatabase is a database with its size and the users that can reach it.
type ClientDatabase struct {
	DatabaseName string          `json:"database_name"`
	SizeMB       float64         `json:"size_mb"`
	Tables       int             `json:"tables"`
	Grants       []ClientDBGrant `json:"grants"`
	// Users and DatabaseUser keep older clients working.
	Users        []string `json:"users"`
	DatabaseUser string   `json:"database_user"`
}

// ClientDBUser is a database user with the databases it can reach.
type ClientDBUser struct {
	User   string          `json:"user"`
	Grants []ClientDBGrant `json:"grants"`
}

// ClientMySQLOverview is everything the portal's database page shows.
type ClientMySQLOverview struct {
	Prefix     string           `json:"prefix"`
	Databases  []ClientDatabase `json:"databases"`
	Users      []ClientDBUser   `json:"users"`
	Privileges []string         `json:"privileges"`
	Limit      int              `json:"limit"`
}

func mysqlLikePrefix(account string) string {
	return strings.ReplaceAll(account, "_", `\\_`) + `\\_%`
}

// grantDBName escapes _ and % so a grant names exactly one database (they are wildcards).
func grantDBName(db string) string {
	return strings.NewReplacer(`_`, `\_`, `%`, `\%`).Replace(db)
}

// unescapeDBName reverses grantDBName on a mysql.db value as `mysql -B` prints it (batch
// mode escapes the backslash itself, so `demo\_shop` arrives as `demo\\_shop`).
func unescapeDBName(db string) string {
	return strings.NewReplacer(`\\_`, `_`, `\\%`, `%`, `\_`, `_`, `\%`, `%`).Replace(db)
}

// accountObjectName builds "<account>_<suffix>" and validates it.
func accountObjectName(account, suffix, what string, maxLen int) (string, error) {
	suffix = strings.TrimSpace(suffix)
	suffix = strings.TrimPrefix(suffix, account+"_")
	if suffix == "" {
		return "", fmt.Errorf("%s name is required", what)
	}
	name := account + "_" + suffix
	if !IsValidMySQLIdent(name) || len(name) > maxLen {
		return "", fmt.Errorf("%s names may use letters, digits and _ only, %d characters at most including the %s_ prefix", what, maxLen, account)
	}
	return name, nil
}

func ownsDBObject(account, name string) bool {
	return IsValidMySQLIdent(name) && strings.HasPrefix(name, account+"_")
}

// normalizePrivileges validates a privilege list; ALL (or every privilege) becomes ["ALL"].
func normalizePrivileges(in []string) ([]string, error) {
	known := map[string]bool{}
	for _, p := range DBPrivileges {
		known[p.Name] = true
	}
	set := map[string]bool{}
	for _, p := range in {
		p = strings.ToUpper(strings.TrimSpace(p))
		if p == "ALL" || p == "ALL PRIVILEGES" {
			return []string{"ALL"}, nil
		}
		if !known[p] {
			return nil, fmt.Errorf("unknown privilege %q", p)
		}
		set[p] = true
	}
	if len(set) == 0 {
		return nil, fmt.Errorf("pick at least one privilege")
	}
	if len(set) == len(DBPrivileges) {
		return []string{"ALL"}, nil
	}
	var out []string
	for _, p := range DBPrivileges {
		if set[p.Name] {
			out = append(out, p.Name)
		}
	}
	return out, nil
}

// MySQLAccountOverview lists the account's databases, users and grants.
func MySQLAccountOverview(account string) (*ClientMySQLOverview, error) {
	if !IsValidMySQLIdent(account) {
		return nil, fmt.Errorf("invalid account")
	}
	like := mysqlLikePrefix(account)
	ov := &ClientMySQLOverview{Prefix: account + "_", Databases: []ClientDatabase{}, Users: []ClientDBUser{}}
	for _, p := range DBPrivileges {
		ov.Privileges = append(ov.Privileges, p.Name)
	}
	if u, err := NewUserAccountService().GetUser(account); err == nil {
		ov.Limit = ResolveAccountLimits(u).MaxDatabases
	}

	rows, err := mysqlRootQuery(fmt.Sprintf(
		"SELECT s.schema_name, COALESCE(SUM(t.data_length+t.index_length),0), COUNT(t.table_name) "+
			"FROM information_schema.schemata s LEFT JOIN information_schema.tables t ON t.table_schema = s.schema_name "+
			"WHERE s.schema_name LIKE '%s' GROUP BY s.schema_name ORDER BY s.schema_name", like))
	if err != nil {
		return nil, fmt.Errorf("cannot read databases: %w", err)
	}
	dbIndex := map[string]int{}
	for _, r := range rows {
		f := strings.Split(r, "\t")
		if len(f) < 3 || !ownsDBObject(account, f[0]) {
			continue
		}
		size, _ := strconv.ParseFloat(f[1], 64)
		tables, _ := strconv.Atoi(f[2])
		dbIndex[f[0]] = len(ov.Databases)
		ov.Databases = append(ov.Databases, ClientDatabase{
			DatabaseName: f[0], SizeMB: float64(int(size/1024/1024*100)) / 100, Tables: tables,
			Grants: []ClientDBGrant{}, Users: []string{},
		})
	}

	users, _ := mysqlRootQuery(fmt.Sprintf("SELECT DISTINCT user FROM mysql.user WHERE user LIKE '%s' ORDER BY user", like))
	userIndex := map[string]int{}
	for _, u := range users {
		if ownsDBObject(account, u) {
			userIndex[u] = len(ov.Users)
			ov.Users = append(ov.Users, ClientDBUser{User: u, Grants: []ClientDBGrant{}})
		}
	}

	cols := make([]string, len(DBPrivileges))
	for i, p := range DBPrivileges {
		cols[i] = p.Column
	}
	grants, _ := mysqlRootQuery(fmt.Sprintf("SELECT user, db, %s FROM mysql.db WHERE host = 'localhost' AND user LIKE '%s'",
		strings.Join(cols, ", "), like))
	for _, r := range grants {
		f := strings.Split(r, "\t")
		if len(f) < 2+len(DBPrivileges) {
			continue
		}
		user, db := f[0], unescapeDBName(f[1])
		ui, okU := userIndex[user]
		di, okD := dbIndex[db]
		if !okU || !okD {
			continue
		}
		g := ClientDBGrant{User: user, Database: db}
		for i, p := range DBPrivileges {
			if f[2+i] == "Y" {
				g.Privileges = append(g.Privileges, p.Name)
			}
		}
		if len(g.Privileges) == 0 {
			continue
		}
		g.All = len(g.Privileges) == len(DBPrivileges)
		ov.Users[ui].Grants = append(ov.Users[ui].Grants, g)
		ov.Databases[di].Grants = append(ov.Databases[di].Grants, g)
		ov.Databases[di].Users = append(ov.Databases[di].Users, user)
	}
	for i := range ov.Databases {
		sort.Strings(ov.Databases[i].Users)
		if len(ov.Databases[i].Users) > 0 {
			ov.Databases[i].DatabaseUser = ov.Databases[i].Users[0]
		}
	}
	return ov, nil
}

// CreateAccountDatabase creates <account>_<suffix>; with a user suffix it also grants that
// user (created when it does not exist yet, which needs a password) the given privileges.
func CreateAccountDatabase(account, suffix, userSuffix, password string, privileges []string) (string, error) {
	db, err := accountObjectName(account, suffix, "database", 64)
	if err != nil {
		return "", err
	}
	ov, err := MySQLAccountOverview(account)
	if err != nil {
		return "", err
	}
	for _, d := range ov.Databases {
		if d.DatabaseName == db {
			return "", fmt.Errorf("database %s already exists", db)
		}
	}
	if err := CheckCountLimit(account, "databases", len(ov.Databases)); err != nil {
		return "", err
	}
	if err := execMySQLErr(fmt.Sprintf("CREATE DATABASE `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;", db)); err != nil {
		return "", fmt.Errorf("creating the database failed: %w", err)
	}
	if strings.TrimSpace(userSuffix) == "" {
		return db, nil
	}
	user, err := accountObjectName(account, userSuffix, "user", 32)
	if err != nil {
		return db, err
	}
	exists := false
	for _, u := range ov.Users {
		if u.User == user {
			exists = true
		}
	}
	if !exists {
		if err := CreateAccountDBUser(account, userSuffix, password); err != nil {
			return db, fmt.Errorf("database %s created, but the user was not: %w", db, err)
		}
	}
	if len(privileges) == 0 {
		privileges = []string{"ALL"}
	}
	if err := GrantAccountDB(account, user, db, privileges); err != nil {
		return db, fmt.Errorf("database %s created, but granting %s failed: %w", db, user, err)
	}
	return db, nil
}

// DeleteAccountDatabase drops a database and every grant on it.
func DeleteAccountDatabase(account, db string) error {
	if !ownsDBObject(account, db) {
		return fmt.Errorf("database %s is not part of your account", db)
	}
	stmts := []string{fmt.Sprintf("DROP DATABASE IF EXISTS `%s`;", db)}
	// Grants survive DROP DATABASE; remove them so a new database with the same name starts clean.
	stmts = append(stmts, fmt.Sprintf("DELETE FROM mysql.db WHERE db IN ('%s','%s') AND user LIKE '%s';",
		MySQLEscape(db), MySQLEscape(grantDBName(db)), mysqlLikePrefix(account)), "FLUSH PRIVILEGES;")
	return execMySQLErr(strings.Join(stmts, "\n"))
}

// CreateAccountDBUser creates <account>_<suffix> with no access to anything yet.
func CreateAccountDBUser(account, suffix, password string) error {
	user, err := accountObjectName(account, suffix, "user", 32)
	if err != nil {
		return err
	}
	if len(password) < 8 {
		return fmt.Errorf("the password must be at least 8 characters")
	}
	if rows, _ := mysqlRootQuery(fmt.Sprintf("SELECT 1 FROM mysql.user WHERE user = '%s' LIMIT 1", user)); len(rows) > 0 {
		return fmt.Errorf("user %s already exists", user)
	}
	pass := MySQLEscape(password)
	var stmts []string
	for _, h := range AccountDBHosts() {
		stmts = append(stmts, fmt.Sprintf("CREATE USER '%s'@'%s' IDENTIFIED BY '%s';", user, h, pass))
	}
	return execMySQLErr(strings.Join(stmts, "\n"))
}

// SetAccountDBUserPassword changes a database user's password.
func SetAccountDBUserPassword(account, user, password string) error {
	if !ownsDBObject(account, user) || user == account {
		return fmt.Errorf("user %s is not part of your account", user)
	}
	if len(password) < 8 {
		return fmt.Errorf("the password must be at least 8 characters")
	}
	pass := MySQLEscape(password)
	var stmts []string
	for _, h := range AccountDBHosts() {
		stmts = append(stmts, fmt.Sprintf("CREATE USER IF NOT EXISTS '%[1]s'@'%[2]s' IDENTIFIED BY '%[3]s'; ALTER USER '%[1]s'@'%[2]s' IDENTIFIED BY '%[3]s';", user, h, pass))
	}
	return execMySQLErr(strings.Join(stmts, "\n"))
}

// DeleteAccountDBUser drops a database user (its grants go with it).
func DeleteAccountDBUser(account, user string) error {
	if !ownsDBObject(account, user) || user == account {
		return fmt.Errorf("user %s is not part of your account", user)
	}
	var stmts []string
	for _, h := range AccountDBHosts() {
		stmts = append(stmts, fmt.Sprintf("DROP USER IF EXISTS '%s'@'%s';", user, h))
	}
	return execMySQLErr(strings.Join(stmts, "\n"))
}

// GrantAccountDB sets exactly these privileges for user on db (replacing earlier ones).
func GrantAccountDB(account, user, db string, privileges []string) error {
	if !ownsDBObject(account, user) || user == account {
		return fmt.Errorf("user %s is not part of your account", user)
	}
	if !ownsDBObject(account, db) {
		return fmt.Errorf("database %s is not part of your account", db)
	}
	privs, err := normalizePrivileges(privileges)
	if err != nil {
		return err
	}
	list := strings.Join(privs, ", ")
	if privs[0] == "ALL" {
		list = "ALL PRIVILEGES"
	}
	target := grantDBName(db)
	// Start from nothing (REVOKE errors when there was nothing to revoke, which is fine),
	// including grants an older panel wrote with the unescaped name.
	for _, h := range AccountDBHosts() {
		_ = execMySQLErr(fmt.Sprintf("REVOKE ALL PRIVILEGES ON `%s`.* FROM '%s'@'%s';", target, user, h))
		_ = execMySQLErr(fmt.Sprintf("REVOKE ALL PRIVILEGES ON `%s`.* FROM '%s'@'%s';", db, user, h))
	}
	var grants []string
	for _, h := range AccountDBHosts() {
		grants = append(grants, fmt.Sprintf("GRANT %s ON `%s`.* TO '%s'@'%s';", list, target, user, h))
	}
	return execMySQLErr(strings.Join(grants, "\n") + "\nFLUSH PRIVILEGES;")
}

// RevokeAccountDB removes user's access to db.
func RevokeAccountDB(account, user, db string) error {
	if !ownsDBObject(account, user) || !ownsDBObject(account, db) {
		return fmt.Errorf("not part of your account")
	}
	return execMySQLErr(fmt.Sprintf("DELETE FROM mysql.db WHERE user = '%s' AND db IN ('%s','%s');\nFLUSH PRIVILEGES;",
		user, MySQLEscape(db), MySQLEscape(grantDBName(db))))
}
