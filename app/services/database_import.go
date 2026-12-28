package services

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
)

var (
	dumpDefinerRe = regexp.MustCompile("DEFINER\\s*=\\s*(`[^`]*`|'[^']*'|[^\\s@]+)\\s*@\\s*(`[^`]*`|'[^']*'|[^\\s*]+)")
	charsetRe     = regexp.MustCompile(`^[a-z0-9_]{2,64}$`)
)

// dumpFilter makes a dump from another server loadable by the account's own database user:
// no DEFINER of a user that does not exist here, no jump to another database, no
// statements that need server privileges. Only statement lines are touched, never rows.
type dumpFilter struct {
	src *bufio.Reader
	out []byte
	mid bool // inside a line longer than the buffer
	err error
}

func newDumpFilter(r io.Reader) io.Reader {
	return &dumpFilter{src: bufio.NewReaderSize(r, 256<<10)}
}

func (d *dumpFilter) Read(p []byte) (int, error) {
	for len(d.out) == 0 {
		if d.err != nil {
			return 0, d.err
		}
		chunk, err := d.src.ReadSlice('\n')
		start := !d.mid
		d.mid = errors.Is(err, bufio.ErrBufferFull)
		if err != nil && !d.mid {
			d.err = err
		}
		if start {
			chunk = filterDumpLine(chunk)
		}
		d.out = chunk // valid until the next ReadSlice, which only happens once it is drained
	}
	n := copy(p, d.out)
	d.out = d.out[n:]
	return n, nil
}

func filterDumpLine(line []byte) []byte {
	head := line
	if len(head) > 200 {
		head = head[:200]
	}
	up := bytes.ToUpper(bytes.TrimSpace(head))
	has := func(p string) bool { return bytes.HasPrefix(up, []byte(p)) }
	switch {
	case has("/*M!999999"), has("USE `"), has("CREATE DATABASE"),
		has("SET @@GLOBAL.GTID"), has("SET @@SESSION.SQL_LOG_BIN"), has("SET @MYSQLDUMP_TEMP_LOG_BIN"):
		return []byte("\n")
	case has("/*!") || has("CREATE"):
		return dumpDefinerRe.ReplaceAll(line, nil)
	case has(")") || has("`"):
		// Table options and column lines: MySQL 8 collations MariaDB does not know.
		return bytes.ReplaceAll(line, []byte("utf8mb4_0900_ai_ci"), []byte("utf8mb4_unicode_ci"))
	}
	return line
}

// ImportDatabase creates db for the account and loads a dump into it. The client runs as the
// account (Linux user and database user), so a dump can do nothing its owner could not.
func ImportDatabase(ctx context.Context, account, db, charset, collation string, dump io.Reader) error {
	if !ownsDBObject(account, db) {
		return fmt.Errorf("the name does not start with %s_", account)
	}
	tenant, err := LookupTenant(account)
	if err != nil {
		return err
	}
	if !charsetRe.MatchString(charset) || !charsetRe.MatchString(collation) || !strings.HasPrefix(collation, charset) ||
		strings.Contains(collation, "0900") {
		charset, collation = "utf8mb4", "utf8mb4_unicode_ci"
	}
	if err := execMySQLErr(fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET %s COLLATE %s;", db, charset, collation)); err != nil {
		return err
	}
	pass := LoadAccountMySQLPassword(account)
	if pass == "" {
		return fmt.Errorf("the account has no database password: reset it on the Users page")
	}
	cmd := tenant.Command("mysql", "--protocol=socket", "-u", account, "--binary-mode", "--max-allowed-packet=1G",
		"--default-character-set=utf8mb4", "--init-command=SET SESSION FOREIGN_KEY_CHECKS=0", db)
	cmd.Env = append(cmd.Env, "MYSQL_PWD="+pass)
	cmd.Stdin = newDumpFilter(dump)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Kill() })
	defer stop()
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		for _, l := range strings.Split(stderr.String(), "\n") {
			if strings.HasPrefix(l, "ERROR") { // the client also echoes the statement
				return errors.New(l)
			}
		}
		if msg := lastLines(stderr.String(), 3); msg != "" {
			return errors.New(msg)
		}
		return err
	}
	return nil
}
