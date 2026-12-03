package dbengines

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"goravel/app/facades"
	"goravel/app/paths"
	"goravel/app/services"
)

func mysqlRootPassword() string {
	secretFile := paths.EtcAKpanelSecrets + "/mysql_root"
	if b, err := os.ReadFile(secretFile); err == nil && strings.TrimSpace(string(b)) != "" {
		return strings.TrimSpace(string(b))
	}
	if p := facades.Config().GetString("akpanel.mysql_root_password"); p != "" {
		return p
	}
	return ""
}

// ProvisionMySQLUser creates a scoped MySQL/MariaDB user for a hosting account.
func ProvisionMySQLUser(username, password string) error {
	if password == "" {
		return fmt.Errorf("password required for mysql user")
	}
	if !services.IsValidMySQLIdent(username) {
		return fmt.Errorf("invalid mysql user name")
	}
	rootPass := mysqlRootPassword()
	pw := services.MySQLEscape(password)
	var sb strings.Builder
	for _, h := range services.AccountDBHosts() {
		u := fmt.Sprintf("'%s'@'%s'", username, h)
		fmt.Fprintf(&sb, "CREATE USER IF NOT EXISTS %[1]s IDENTIFIED BY '%[2]s';ALTER USER %[1]s IDENTIFIED BY '%[2]s';", u, pw)
		fmt.Fprintf(&sb, "GRANT ALL PRIVILEGES ON `%[1]s_%%`.* TO %[2]s;GRANT ALL PRIVILEGES ON `%[1]s`.* TO %[2]s;", username, u)
	}
	sb.WriteString("FLUSH PRIVILEGES;")
	scopedSQL := sb.String()

	if rootPass != "" {
		cmd := services.WithMySQLPassword(exec.Command("mysql", "-u", "root", "-e", scopedSQL), rootPass)
		if err := cmd.Run(); err == nil {
			services.PersistAccountMySQLPassword(username, password)
			return nil
		}
	}
	if err := services.ExecMySQL(scopedSQL); err != nil {
		return err
	}
	services.PersistAccountMySQLPassword(username, password)
	return nil
}

// ProvisionPostgreSQLUser creates a PostgreSQL role and default database.
func ProvisionPostgreSQLUser(username, password string) error {
	if password == "" {
		return fmt.Errorf("password required for postgresql user")
	}
	dbName := username + "_db"
	// Escape single quotes in password for psql
	safePass := strings.ReplaceAll(password, "'", "''")
	sql := fmt.Sprintf(
		"DO $$ BEGIN IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = '%s') THEN CREATE ROLE \"%s\" LOGIN PASSWORD '%s'; END IF; END $$;"+
			"SELECT 'CREATE DATABASE \"%s\" OWNER \"%s\"' WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = '%s')\\gexec",
		username, username, safePass, dbName, username, dbName,
	)
	return psql(sql)
}

// psql runs SQL as the postgres superuser without a shell (the SQL is one argument).
func psql(sql string) error {
	cmd := exec.Command("runuser", "-u", "postgres", "--", "psql", "-X", "-v", "ON_ERROR_STOP=1", "-c", sql)
	cmd.Dir = "/tmp"
	return cmd.Run()
}

// DropMySQLUser removes scoped MySQL users (best-effort).
func DropMySQLUser(username string) {
	var sb strings.Builder
	for _, h := range services.AccountDBHosts() {
		fmt.Fprintf(&sb, "DROP USER IF EXISTS '%s'@'%s';", username, h)
	}
	sql := sb.String() + "FLUSH PRIVILEGES;"
	_ = services.ExecMySQL(sql)
}

// DropPostgreSQLUser drops role and database (best-effort).
func DropPostgreSQLUser(username string) {
	dbName := username + "_db"
	sql := fmt.Sprintf("DROP DATABASE IF EXISTS \"%s\"; DROP ROLE IF EXISTS \"%s\";", dbName, username)
	_ = psql(sql)
}
