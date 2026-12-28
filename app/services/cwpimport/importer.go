package cwpimport

import (
	"archive/tar"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"goravel/app/facades"
	"goravel/app/models"
	"goravel/app/paths"
	"goravel/app/services"
	"goravel/app/services/provisioning"
)

// job imports one account. A second run on the same account ("sync") copies files,
// databases and mail again and skips the one-time steps that are already done.
type job struct {
	st        *State
	pub       func(func(*State)) // changes the state under the manager's lock
	packageID string
	email     string
	sites     []site // everything but the main domain
	tenant    *services.TenantIdentity
	vmail     *services.TenantIdentity

	// live source
	r   *remote
	inv *inventory
	// file source
	file      *Backup
	dumpsPath string

	owned     map[string]bool            // domains of the account that exist here
	boxes     map[string]bool            // hosted mailboxes, "user@domain"
	delivered map[string]map[string]bool // maildir folder → message names already here
	fileErrs  int
	lastTick  time.Time
}

func (j *job) log(f string, a ...any) {
	msg := time.Now().Format("15:04:05") + "  " + fmt.Sprintf(f, a...)
	j.pub(func(s *State) {
		s.Log = append(s.Log, msg)
		if len(s.Log) > 600 {
			s.Log = s.Log[len(s.Log)-600:]
		}
	})
}

// warn records something the administrator has to look at.
func (j *job) warn(f string, a ...any) {
	msg := fmt.Sprintf(f, a...)
	j.pub(func(s *State) {
		if len(s.Warnings) < 200 {
			s.Warnings = append(s.Warnings, msg)
		}
	})
	j.log("Attention: %s", msg)
}

func (j *job) step(name string, pct int) {
	j.pub(func(s *State) { s.Step, s.Progress = name, pct })
	j.log("%s", name)
}

func (j *job) count(k string, n int) {
	if n > 0 {
		j.pub(func(s *State) { s.Counts[k] += n })
	}
}

// once runs a step that must not repeat on a later sync.
func (j *job) once(name string, fn func()) {
	if j.st.Done[name] {
		return
	}
	fn()
	j.pub(func(s *State) { s.Done[name] = true })
}

func (j *job) run(ctx context.Context) error {
	user, main := j.st.Username, j.st.MainDomain
	if j.r != nil {
		if err := j.checkSpace(ctx); err != nil {
			return err
		}
	}
	if !j.st.Done["account"] {
		if o := siteOwner(main); o != "" {
			return fmt.Errorf("%s is already a site on this server (owner: %s)", main, o)
		}
		j.step("Creating the account", 3)
		plan := &provisioning.UserProvisionPlan{
			Username: user, Password: services.RandomPassword(24), MainDomain: main, PackageID: j.packageID, BackupEnabled: true,
		}
		if err := provisioning.GetUserOrchestrator().ProvisionUser(ctx, plan); err != nil {
			return fmt.Errorf("the account could not be created: %w", err)
		}
		if u, err := services.NewUserAccountService().GetUser(user); err == nil && j.email != "" {
			u.Email = j.email // set afterwards: provisioning would make a mailbox of it
			_ = services.NewUserAccountService().SaveUser(*u)
		}
		j.pub(func(s *State) { s.Done["account"] = true })
	}
	var err error
	if j.tenant, err = services.LookupTenant(user); err != nil {
		return err
	}
	if j.vmail, err = services.VmailIdentity(); err != nil {
		return err
	}
	j.createSites()
	if err := ctx.Err(); err != nil {
		return err
	}
	if j.r != nil {
		err = j.runLive(ctx)
	} else {
		err = j.runFile(ctx)
	}
	if err != nil {
		return err
	}
	j.step("Checking", 97)
	if jobs, e := services.GetClientService().ListCronJobs(user); e == nil {
		off := 0
		for _, c := range jobs {
			if c.Description == services.ImportedCronNote && !c.IsEnabled {
				off++
			}
		}
		if off > 0 {
			j.warn("Imported scheduled jobs that are switched off, so they do not run on both servers: %d. Switch them on in the account's panel after the domain points here.", off)
		}
	}
	if u, e := services.NewUserAccountService().GetUser(user); e == nil {
		if lim := services.ResolveAccountLimits(u); lim.DiskQuotaMB > 0 && j.st.Counts["megabytes"] > lim.DiskQuotaMB {
			j.warn("The account uses about %d MB and its package allows %d MB: choose a bigger package.", j.st.Counts["megabytes"], lim.DiskQuotaMB)
		}
	}
	return nil
}

// ── sites ────────────────────────────────────────────────────────────────────

func (j *job) home() string { return paths.UserHome(j.st.Username) }

// mapHome turns a path inside the old home into its place here. The main site lives in
// domains/<domain>/public_html; ~/public_html is a link to it, so old absolute paths in
// configuration files keep working. ok is false for what is not copied.
func (j *job) mapHome(rel string) (string, bool) {
	rel = strings.Trim(path.Clean("/"+rel), "/")
	first, rest, _ := strings.Cut(rel, "/")
	switch first {
	case "", "backups", "tmp":
		return "", false
	case "public_html":
		return strings.TrimSuffix("domains/"+j.st.MainDomain+"/public_html/"+rest, "/"), true
	}
	return rel, true
}

// docroot maps an absolute document root of the old server; "" when it was elsewhere.
func (j *job) docroot(p string) string {
	home := "/home/" + j.st.Username
	p = path.Clean("/" + strings.TrimSpace(p))
	if p == "/" || p == home {
		return ""
	}
	rel, ok := strings.CutPrefix(p, home+"/")
	if !ok {
		return ""
	}
	if rel, ok = j.mapHome(rel); !ok {
		return ""
	}
	return rel
}

func (j *job) createSites() {
	user, main := j.st.Username, j.st.MainDomain
	first := !j.st.Done["sites"]
	defer j.pub(func(s *State) { s.Done["sites"] = true })
	if first {
		j.removeWelcome("domains/"+main+"/public_html", main)
		j.count("domains", 1)
	}
	have := map[string]bool{main: true}
	j.owned = have
	_ = j.tenant.Do(func() error {
		link := filepath.Join(j.home(), "public_html")
		if _, err := os.Lstat(link); err == nil {
			return nil
		}
		return os.Symlink("domains/"+main+"/public_html", link)
	})
	acc, err := services.NewUserAccountService().GetUser(user)
	if err != nil {
		j.warn("Addon domains were not created: %v", err)
		return
	}
	if len(j.sites) > 0 && first {
		j.step("Creating the other domains", 8)
	}
	// Addon domains first: a subdomain needs its parent.
	sort.SliceStable(j.sites, func(a, b int) bool { return j.sites[a].Label == "" && j.sites[b].Label != "" })
	for _, s := range j.sites {
		if have[s.Domain] || s.Domain == "www."+main {
			continue
		}
		if o := siteOwner(s.Domain); o == user {
			have[s.Domain] = true
			continue
		} else if o != "" {
			j.warn("%s was skipped: it is already a site on this server (owner: %s).", s.Domain, o)
			continue
		}
		rel := j.docroot(s.Path)
		if rel == "" {
			if s.Path != "" {
				j.warn("%s: its folder %s is outside the account and was not copied.", s.Domain, s.Path)
			}
			rel = "domains/" + s.Domain + "/public_html"
		}
		// The folder is made by the account itself, before any of its files arrive.
		if err := j.tenant.Do(func() error { return os.MkdirAll(filepath.Join(j.home(), rel), 0755) }); err != nil {
			j.warn("%s: %v", s.Domain, err)
			continue
		}
		if s.Label != "" && have[s.Parent] {
			_, err = provisioning.GetOrchestrator().CreateSubdomain(context.Background(), provisioning.SubdomainRequest{
				Name: s.Label, Parent: s.Parent, Path: rel,
			})
		} else {
			plan := &provisioning.ProvisionPlan{
				Domain: s.Domain, OwnerUsername: user, PackageID: acc.PackageID, RootPath: filepath.Join(j.home(), rel),
				PHPVersion: acc.PHPVersion, CreateDNS: true, ServerIP: services.NewDNSService().GetSystemIPv4(), IsClientSite: true,
			}
			_, err = provisioning.GetOrchestrator().ProvisionWebsite(context.Background(), plan)
		}
		if err != nil {
			j.warn("%s was not created: %v", s.Domain, err)
			continue
		}
		have[s.Domain] = true
		j.removeWelcome(rel, s.Domain)
		j.count("domains", 1)
		j.log("Added %s", s.Domain)
	}
}

// siteOwner returns who owns a site on this server ("" when there is no such site).
func siteOwner(domain string) string {
	if facades.Orm() == nil {
		return ""
	}
	var w models.Website
	if err := facades.Orm().Query().Where("domain = ?", domain).First(&w); err != nil || w.ID == 0 {
		return ""
	}
	if w.OwnerUsername == "" {
		return "root"
	}
	return w.OwnerUsername
}

// removeWelcome deletes this panel's own start page, which would hide an index.html.
func (j *job) removeWelcome(rel, domain string) {
	p := filepath.Join(j.home(), rel, "index.php")
	want := services.WelcomeIndexPHP(domain, j.st.Username)
	if got, err := services.ReadTenantFile(j.tenant, p); err == nil && (got == want || strings.HasPrefix(want, got)) && got != "" {
		_ = j.tenant.Do(func() error { return os.Remove(p) })
	}
}

// domains are the ones that exist here for this account; before they are created, all of
// the ones the source lists.
func (j *job) domains() map[string]bool {
	if j.owned != nil {
		return j.owned
	}
	out := map[string]bool{j.st.MainDomain: true}
	for _, s := range j.sites {
		out[s.Domain] = true
	}
	return out
}

// ── entries shared by both sources ───────────────────────────────────────────

func diskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

func (j *job) homeEntry(rel string, hdr *tar.Header, r io.Reader) error {
	dst, ok := j.mapHome(rel)
	if !ok {
		return nil
	}
	if rel == "public_html" && hdr.Typeflag == tar.TypeSymlink {
		j.warn("On the old server public_html was a link to %s: check that the site's files are there.", hdr.Linkname)
		return nil
	}
	wrote, err := services.ImportEntry(j.tenant, j.home(), dst, hdr, r, func(l string) string {
		l = strings.TrimPrefix(strings.TrimPrefix(l, "./"), "/")
		if j.file != nil {
			l = strings.TrimPrefix(l, j.file.prefix)
		}
		m, _ := j.mapHome(l)
		return m
	})
	if err != nil {
		if diskFull(err) {
			return fmt.Errorf("the disk is full: %w", err)
		}
		if j.fileErrs++; j.fileErrs <= 20 {
			j.log("%s: %v", rel, err)
		}
		return nil
	}
	if hdr.Typeflag == tar.TypeReg {
		j.addBytes(hdr.Size)
		if wrote {
			j.count("files", 1)
		}
	}
	return nil
}

var bytesPerMB int64 = 1 << 20

func (j *job) addBytes(n int64) {
	j.pub(func(s *State) {
		s.Counts["bytes"] += int(n)
		s.Counts["megabytes"] = int(int64(s.Counts["bytes"]) / bytesPerMB)
	})
	if time.Since(j.lastTick) > 10*time.Second {
		j.lastTick = time.Now()
		j.log("Copied %d MB so far", j.st.Counts["megabytes"])
	}
}

func (j *job) mailEntry(domain, user, rest string, hdr *tar.Header, r io.Reader) error {
	if !j.boxes[user+"@"+domain] || (hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeDir) {
		return nil
	}
	rest = strings.TrimPrefix(rest, "Maildir/")
	if rest == "" || rest == "Maildir" || strings.HasPrefix(rest, "dovecot.index") || strings.Contains(rest, "/dovecot.index") ||
		path.Base(rest) == "maildirsize" {
		return nil
	}
	root := "/var/vmail/" + domain + "/" + user + "/Maildir"
	if hdr.Typeflag == tar.TypeReg {
		dir, base := path.Split(rest)
		if d := path.Base(dir); d == "cur" || d == "new" {
			// A message that was read since the last copy has another name; it is the same one.
			folder := path.Join(root, path.Dir(strings.TrimSuffix(dir, "/")))
			if j.delivered[folder] == nil {
				j.delivered[folder] = existingMessages(folder)
			}
			id, _, _ := strings.Cut(base, ":2,")
			if j.delivered[folder][id] {
				return nil
			}
			j.delivered[folder][id] = true
		} else if _, err := os.Lstat(path.Join(root, rest)); err == nil {
			return nil // subscriptions, uidlist…: the ones in use here win
		}
	}
	wrote, err := services.ImportEntry(j.vmail, root, rest, hdr, r, nil)
	if diskFull(err) {
		return fmt.Errorf("the disk is full: %w", err)
	}
	if err != nil {
		if j.fileErrs++; j.fileErrs <= 20 {
			j.log("%s@%s %s: %v", user, domain, rest, err)
		}
	} else if d := path.Base(path.Dir(rest)); wrote && (d == "cur" || d == "new") {
		j.count("messages", 1)
	}
	return nil
}

func existingMessages(folder string) map[string]bool {
	out := map[string]bool{}
	for _, d := range []string{"cur", "new"} {
		entries, _ := os.ReadDir(filepath.Join(folder, d))
		for _, e := range entries {
			id, _, _ := strings.Cut(e.Name(), ":2,")
			out[id] = true
		}
	}
	return out
}

func (j *job) loadDump(ctx context.Context, db, charset, collation string, r io.Reader) error {
	z, done, err := decompress(r)
	if err != nil {
		return err
	}
	defer done()
	j.log("Database %s", db)
	if err := services.ImportDatabase(ctx, j.st.Username, db, charset, collation, z); err != nil {
		return err
	}
	j.count("databases", 1)
	return nil
}

func (j *job) reportFileErrors() {
	if j.fileErrs > 0 {
		j.warn("%d files could not be written (the first ones are in the log).", j.fileErrs)
		j.fileErrs = 0
	}
}

// ── live source ──────────────────────────────────────────────────────────────

func (j *job) checkSpace(ctx context.Context) error {
	u := j.st.Username
	j.step("Measuring the account", 1)
	paths := []string{shq("/home/" + u)}
	for d := range j.domains() {
		paths = append(paths, shq("/var/vmail/"+d))
	}
	out, err := j.r.run(ctx, "du -sk --exclude="+shq("/home/"+u+"/backups")+" "+strings.Join(paths, " ")+" 2>/dev/null | awk '{s+=$1} END {print s+0}'")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	kb, _ := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if kb == 0 {
		if err != nil {
			j.log("The size is unknown: %v", err)
		}
		return nil
	}
	free := int64(services.FreeBytes("/home") >> 10)
	j.log("%d MB to copy, %d MB free here", kb>>10, free>>10)
	if !j.st.Done["account"] && free < kb+kb/10+(1<<20) {
		return fmt.Errorf("not enough space: the account needs about %d MB (plus 1 GB to spare) and %d MB are free", kb>>10, free>>10)
	}
	return nil
}

func (j *job) runLive(ctx context.Context) error {
	u := j.st.Username
	j.step("Copying files", 12)
	// --hard-dereference: every name of a hard-linked file arrives as a file of its own.
	cmd := "tar -C " + shq("/home/"+u) + " --hard-dereference --warning=no-file-changed --warning=no-file-removed --ignore-failed-read --exclude=./backups --exclude=./tmp -cf - . | gzip -1; r=${PIPESTATUS[0]}; [ $r -le 1 ]"
	err := j.r.stream(ctx, cmd, func(r io.Reader) error {
		return walkTar(ctx, r, func(name string, hdr *tar.Header, r io.Reader) error { return j.homeEntry(name, hdr, r) })
	})
	if err != nil {
		return fmt.Errorf("copying files stopped: %w", err)
	}
	j.reportFileErrors()

	j.step("Copying databases", 55)
	if err := j.liveDatabases(ctx); err != nil {
		return err
	}
	j.step("Copying mail", 72)
	if err := j.liveMail(ctx); err != nil {
		return err
	}
	j.step("DNS, scheduled jobs, FTP and certificates", 88)
	for _, s := range []struct {
		name string
		fn   func(context.Context)
	}{
		{"dns", j.liveDNS}, {"ftp", j.liveFTP}, {"cron", j.liveCron}, {"php", j.livePHP}, {"ssl", j.liveSSL}, {"password", j.livePassword},
	} {
		j.once(s.name, func() { s.fn(ctx) })
		if err := ctx.Err(); err != nil {
			j.pub(func(st *State) { delete(st.Done, s.name) })
			return err
		}
	}
	return nil
}

func (j *job) liveDatabases(ctx context.Context) error {
	u := j.st.Username
	meta := map[string]row{}
	if rows, err := j.r.query(ctx, "SELECT schema_name AS name, default_character_set_name AS cs, default_collation_name AS co FROM information_schema.schemata"); err == nil {
		for _, m := range rows {
			meta[m.get("name")] = m
		}
	}
	for _, db := range j.inv.databases(u) {
		cmd := "mysqldump --single-transaction --quick --routines --triggers --events --default-character-set=utf8mb4 " + shq(db) + " | gzip -1"
		err := j.r.stream(ctx, cmd, func(r io.Reader) error {
			return j.loadDump(ctx, db, meta[db].get("cs"), meta[db].get("co"), r)
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			j.warn("Database %s was not copied completely: %v", db, err)
		}
	}

	esc := strings.ReplaceAll(u, "_", `\_`)
	where := fmt.Sprintf(" WHERE user = '%s' OR user LIKE '%s\\_%%'", u, esc)
	users, err := j.r.query(ctx, "SELECT * FROM mysql.user"+where)
	if err != nil {
		j.warn("Database users could not be read: %v", err)
		return ctx.Err()
	}
	grants, err := j.r.query(ctx, "SELECT * FROM mysql.db"+where)
	if err != nil {
		j.warn("Database permissions could not be read: %v", err)
	}
	hashes := map[string]string{}
	for _, m := range users {
		name, h := m.get("user"), strings.ToUpper(m.get("password", "authentication_string"))
		if hashes[name] == "" || m.get("host") == "localhost" {
			hashes[name] = h
		}
		if h := m.get("host"); h != "localhost" && h != "127.0.0.1" && h != "::1" && name != "" {
			j.log("%s could also connect from %s; here it connects from this server only", name, h)
		}
	}
	created := map[string]bool{}
	for name, h := range hashes {
		if name == u {
			j.once("dbpassword", func() {
				if err := services.AllowOldDBPassword(u, h); err != nil {
					j.warn("Sites that connect to MariaDB as %s need the new database password: %v", u, err)
				}
			})
			continue
		}
		made, err := services.ImportDBUser(u, name, h)
		if err != nil {
			j.warn("Database user %s was not created: %v", name, err)
			continue
		}
		if made {
			created[name] = true
			j.count("db_users", 1)
		}
	}
	for _, g := range grants {
		name := g.get("user")
		db := strings.NewReplacer(`\_`, `_`, `\%`, `%`).Replace(g.get("db"))
		if name == u {
			if !strings.HasPrefix(db, u) {
				j.warn("%s could use the database %s, which belongs to someone else: it was not copied.", name, db)
			}
			continue
		}
		if !created[name] {
			continue
		}
		targets := []string{db}
		if strings.HasSuffix(db, "%") {
			targets = j.inv.databases(u)
		}
		for _, t := range targets {
			if err := services.GrantAccountDB(u, name, t, privileges(g)); err != nil {
				j.warn("%s has no access to %s: %v", name, t, err)
			}
		}
	}
	return nil
}

func privileges(g row) []string {
	var out []string
	for _, p := range services.DBPrivileges {
		if strings.EqualFold(g[strings.ToLower(p.Column)], "Y") {
			out = append(out, p.Name)
		}
	}
	if len(out) >= len(services.DBPrivileges)-2 {
		return []string{"ALL"} // older MariaDB lacks a column or two
	}
	return out
}

func (j *job) liveMail(ctx context.Context) error {
	doms := j.domains()
	var boxes []services.ImportedMailbox
	perDomain := map[string]int{}
	for _, m := range j.inv.mailboxes {
		email := strings.ToLower(m.get("username", "email"))
		_, d, _ := strings.Cut(email, "@")
		if !doms[d] {
			continue
		}
		if !services.IsMailAddress(email) {
			j.warn("Mailbox %q was skipped: the address is not supported.", email)
			continue
		}
		hash := m.get("password")
		if services.MailHashFor(hash) == "" {
			j.warn("%s got a random password (the old one is in an unknown format): set a new one.", email)
		}
		quota, _ := strconv.ParseInt(m.get("quota"), 10, 64)
		if quota >= 1<<20 { // stored in bytes
			quota >>= 20
		}
		if a := m.get("active"); a == "0" {
			j.warn("Mailbox %s was switched off on the old server; here it is active.", email)
		}
		boxes = append(boxes, services.ImportedMailbox{Email: email, Hash: hash, QuotaMB: int(quota)})
		j.boxes[email] = true
		perDomain[d]++
	}
	if len(boxes) > 0 {
		added, err := services.NewEmailService().ImportMailboxes(boxes)
		if err != nil {
			return fmt.Errorf("mailboxes could not be created: %w", err)
		}
		j.count("mailboxes", len(added))
	}
	for d := range perDomain {
		j.log("Mail of %s", d)
		cmd := "tar -C /var/vmail --warning=no-file-changed --warning=no-file-removed --ignore-failed-read -cf - " + shq(d) + " | gzip -1; r=${PIPESTATUS[0]}; [ $r -le 1 ]"
		err := j.r.stream(ctx, cmd, func(r io.Reader) error {
			return walkTar(ctx, r, func(name string, hdr *tar.Header, r io.Reader) error {
				p := strings.SplitN(name, "/", 3)
				if len(p) < 3 {
					return nil
				}
				return j.mailEntry(strings.ToLower(p[0]), strings.ToLower(p[1]), p[2], hdr, r)
			})
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if diskFull(err) {
				return err
			}
			j.warn("Mail of %s was not copied completely: %v", d, err)
		}
	}
	j.reportFileErrors()

	j.once("forwarders", func() {
		var list []services.EmailAlias
		for _, a := range j.inv.aliases {
			src := strings.ToLower(a.get("address", "source"))
			_, d, _ := strings.Cut(src, "@")
			if !doms[d] || a.get("active") == "0" {
				continue
			}
			var to []string
			for _, g := range strings.Split(a.get("goto", "destination"), ",") {
				g = strings.ToLower(strings.TrimSpace(g))
				if strings.Contains(g, "@autoreply.") {
					j.warn("%s had an automatic reply: set it up again.", src)
				} else if g != "" {
					to = append(to, g)
				}
			}
			if len(to) == 0 || (len(to) == 1 && to[0] == src) {
				continue // CWP keeps one of these for every mailbox
			}
			for _, g := range to {
				if !services.IsMailAddress(g) {
					j.warn("The forwarder %s → %s was skipped: only e-mail addresses are supported.", src, g)
					continue
				}
				list = append(list, services.EmailAlias{Source: src, Destination: g})
			}
		}
		j.count("forwarders", services.NewEmailService().ImportAliases(list))
	})
	return nil
}

func (j *job) liveDNS(ctx context.Context) {
	dns := services.NewDNSService()
	newIP := dns.GetSystemIPv4()
	old := map[string]bool{}
	for ip := range j.inv.ips {
		old[ip] = true
	}
	if ip := net.ParseIP(j.inv.user(j.st.Username).get("ip_address", "ip")); ip != nil {
		old[ip.String()] = true
	}
	delete(old, newIP)
	for d := range j.domains() {
		zone, err := dns.GetZone(d)
		if err != nil || zone == nil {
			continue // a subdomain without a zone of its own
		}
		text, err := j.r.run(ctx, "cat "+shq("/var/named/"+d+".db"))
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			j.log("%s has no DNS zone on the old server", d)
			continue
		}
		src := parseZone(d, text)
		merged := mergeZone(d, zone.Records, src, old, newIP)
		bad, err := dns.ReplaceZoneRecords(d, merged)
		for _, b := range bad {
			j.warn("DNS of %s: a record was skipped: %s", d, b)
		}
		if err != nil {
			j.warn("The DNS records of %s were not imported: %v", d, err)
			continue
		}
		n := 0
		for _, r := range merged {
			if r.Comment == "Imported from CWP" {
				n++
			}
		}
		j.count("dns_records", max(n-len(bad), 0))
	}
}

func (j *job) liveFTP(ctx context.Context) {
	out, err := j.r.run(ctx, "cat /etc/pure-ftpd/pureftpd.passwd 2>/dev/null || true")
	if err != nil {
		return
	}
	u := j.st.Username
	for _, l := range strings.Split(out, "\n") {
		p := strings.Split(l, ":")
		if len(p) < 6 || p[0] == u {
			continue
		}
		home := path.Clean(strings.ReplaceAll(p[5], "/./", "/"))
		if home != "/home/"+u && !strings.HasPrefix(home, "/home/"+u+"/") {
			continue
		}
		rel := j.docroot(home)
		made, err := services.GetClientService().ImportFTPUser(u, p[0], p[1], filepath.Join(j.home(), rel))
		if err != nil {
			j.warn("The FTP login %s was not created: %v", p[0], err)
		} else if !made {
			j.warn("The FTP login %s already exists here and was left alone.", p[0])
		} else {
			j.count("ftp", 1)
		}
	}
}

var altPHPRe = regexp.MustCompile(`(?:/opt/alt/php(?:-fpm)?(\d)(\d+)/usr/bin/php|/usr/local/bin/php)(\s|$)`)

// cronCommand points PHP paths of the old server at the PHP of this one.
func cronCommand(c string, installed func(string) bool) (string, string) {
	missing := ""
	c = altPHPRe.ReplaceAllStringFunc(c, func(m string) string {
		g := altPHPRe.FindStringSubmatch(m)
		if g[1] != "" {
			v := g[1] + "." + g[2]
			if installed(v) {
				return "/usr/bin/php" + v + g[3]
			}
			missing = v
		}
		return "/usr/bin/php" + g[3]
	})
	return c, missing
}

func parseCrontab(text string) (jobs []services.ClientCronItem, skipped []string) {
	for _, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") || regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\s*=`).MatchString(l) {
			continue
		}
		n := 5
		if strings.HasPrefix(l, "@") {
			n = 1
		}
		f := strings.Fields(l)
		if len(f) <= n {
			skipped = append(skipped, l)
			continue
		}
		cmd := l
		for i := 0; i < n; i++ {
			cmd = strings.TrimLeft(strings.TrimPrefix(strings.TrimLeft(cmd, " \t"), f[i]), " \t")
		}
		schedule, err := services.NormalizeCronSchedule(strings.Join(f[:n], " "))
		if err != nil {
			skipped = append(skipped, l)
			continue
		}
		jobs = append(jobs, services.ClientCronItem{Schedule: schedule, Command: strings.ReplaceAll(cmd, `\%`, "%")})
	}
	return
}

func (j *job) liveCron(ctx context.Context) {
	out, err := j.r.run(ctx, "crontab -l -u "+shq(j.st.Username)+" 2>/dev/null || true")
	if err != nil {
		return
	}
	jobs, skipped := parseCrontab(out)
	for _, l := range skipped {
		j.warn("The scheduled job %q was skipped: this kind of schedule is not supported.", l)
	}
	for i := range jobs {
		cmd, missing := cronCommand(jobs[i].Command, paths.PHPFPMInstalled)
		if missing != "" {
			j.warn("A scheduled job used PHP %s, which is not installed here: it uses the default version now.", missing)
		}
		jobs[i].Command = cmd
	}
	n, err := services.GetClientService().ImportCronJobs(j.st.Username, jobs)
	if err != nil {
		j.warn("Scheduled jobs were not imported: %v", err)
	}
	if n < len(jobs) {
		j.warn("%d of %d scheduled jobs were imported.", n, len(jobs))
	}
	j.count("cron", n)
}

func (j *job) vhost(ctx context.Context, d string) string {
	out, _ := j.r.run(ctx, fmt.Sprintf("cat /usr/local/apache/conf.d/vhosts/%[1]s.conf /usr/local/apache/conf.d/vhosts/%[1]s.ssl.conf /etc/nginx/conf.d/vhosts/%[1]s.conf /etc/nginx/conf.d/vhosts/%[1]s.ssl.conf 2>/dev/null || true", d))
	return out
}

var vhostPHPRe = regexp.MustCompile(`php-fpm(\d)(\d{1,2})\b`)

func (j *job) livePHP(ctx context.Context) {
	missing := map[string][]string{}
	for d := range j.domains() {
		m := vhostPHPRe.FindStringSubmatch(j.vhost(ctx, d))
		if m == nil {
			continue
		}
		v := m[1] + "." + m[2]
		if !paths.PHPFPMInstalled(v) {
			missing[v] = append(missing[v], d)
			continue
		}
		if msg, err := services.SetSitePHPVersion(d, v); err != nil {
			j.warn("%s stays on the default PHP version: %v", d, err)
		} else {
			j.log("%s uses PHP %s %s", d, v, msg)
		}
	}
	for v, list := range missing {
		sort.Strings(list)
		j.warn("%s used PHP %s, which is not installed here: install it on the PHP page, or test the site with the default version.", strings.Join(list, ", "), v)
	}
}

var (
	certFileRe = regexp.MustCompile(`(?mi)^\s*(?:SSLCertificateFile|ssl_certificate)\s+"?([^\s;"]+)`)
	keyFileRe  = regexp.MustCompile(`(?mi)^\s*(?:SSLCertificateKeyFile|ssl_certificate_key)\s+"?([^\s;"]+)`)
	caFileRe   = regexp.MustCompile(`(?mi)^\s*(?:SSLCertificateChainFile|SSLCACertificateFile)\s+"?([^\s;"]+)`)
)

func (j *job) liveSSL(ctx context.Context) {
	for d := range j.domains() {
		conf := j.vhost(ctx, d)
		first := func(re *regexp.Regexp) string {
			if m := re.FindStringSubmatch(conf); m != nil && strings.HasPrefix(m[1], "/") {
				return m[1]
			}
			return ""
		}
		read := func(files ...string) string {
			for _, f := range files {
				if f == "" {
					continue
				}
				if out, err := j.r.run(ctx, "cat "+shq(f)+" 2>/dev/null"); err == nil && strings.Contains(out, "-----BEGIN") {
					return out
				}
			}
			return ""
		}
		cert := read(first(certFileRe), "/etc/pki/tls/certs/"+d+".bundle", "/etc/pki/tls/certs/"+d+".cert", "/etc/pki/tls/certs/"+d+".crt")
		key := read(first(keyFileRe), "/etc/pki/tls/private/"+d+".key")
		if ctx.Err() != nil {
			return
		}
		leaf := firstCert(cert)
		if leaf == nil || key == "" || string(leaf.RawIssuer) == string(leaf.RawSubject) {
			continue // none, or self-signed like the one that is already here
		}
		if err := services.NewSecurityService().InstallCustomCertificate(d, cert, key, read(first(caFileRe))); err != nil {
			j.warn("The certificate of %s was not imported: %v", d, err)
			continue
		}
		j.count("certificates", 1)
		j.warn("The certificate of %s works until %s and does not renew itself: issue a new one on the SSL page once the domain points here.", d, leaf.NotAfter.Format("2006-01-02"))
	}
}

func firstCert(p string) *x509.Certificate {
	b, _ := pem.Decode([]byte(p))
	if b == nil {
		return nil
	}
	c, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return nil
	}
	return c
}

func (j *job) livePassword(ctx context.Context) {
	out, err := j.r.run(ctx, "getent shadow "+shq(j.st.Username)+" | cut -d: -f2")
	if err == nil {
		err = services.ImportAccountPassword(j.st.Username, strings.TrimSpace(out))
	}
	if err != nil {
		j.warn("The account has a new random password: set one on the Users page (%v).", err)
		return
	}
	j.log("The account keeps its old password for the panel, FTP and SSH")
}

// ── backup file ──────────────────────────────────────────────────────────────

func (j *job) runFile(ctx context.Context) error {
	doms := j.domains()
	loaded := map[string]bool{}
	dump := func(name string, r io.Reader) error {
		db := dumpIn(name, j.st.Username)
		if db == "" {
			return nil
		}
		if loaded[db] {
			j.log("Skipped another dump of %s (%s)", db, name)
			return nil
		}
		loaded[db] = true
		if err := j.loadDump(ctx, db, "", "", r); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			j.warn("Database %s was not loaded completely: %v", db, err)
		}
		return nil
	}
	if j.dumpsPath != "" {
		j.step("Loading databases", 15)
		if err := j.loadDumpFolder(ctx, dump); err != nil {
			return err
		}
	}
	j.step("Unpacking the backup", 25)
	other := map[string]bool{}
	err := walkBackup(ctx, j.file.Path, func(name string, hdr *tar.Header, r io.Reader) error {
		if d, u, rest := mailIn(name); d != "" && doms[d] && services.IsMailAddress(u+"@"+d) {
			if email := u + "@" + d; !j.boxes[email] && (rest != "" || hdr.Typeflag == tar.TypeDir) {
				added, err := services.NewEmailService().ImportMailboxes([]services.ImportedMailbox{{Email: email}})
				if err != nil {
					return fmt.Errorf("mailbox %s could not be created: %w", email, err)
				}
				j.boxes[email] = true
				if len(added) > 0 {
					j.count("mailboxes", 1)
					j.warn("Mailbox %s got a random password (backups do not have it): set a new one.", email)
				}
			}
			return j.mailEntry(d, u, rest, hdr, r)
		} else if d != "" && !doms[d] {
			other[d] = true
		}
		if hdr.Typeflag == tar.TypeReg && dumpIn(name, j.st.Username) != "" {
			return dump(name, r)
		}
		if j.file.HasFiles {
			if rel, ok := strings.CutPrefix(name, j.file.prefix); ok && rel != "" {
				return j.homeEntry(rel, hdr, r)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("unpacking stopped: %w", err)
	}
	j.reportFileErrors()
	for d := range other {
		j.warn("The backup has mail for %s, which is not one of the domains you entered: it was skipped.", d)
	}
	if len(loaded) == 0 {
		j.warn("No databases were found in the backup. CWP often keeps them apart, in backups/mysql: enter that folder and run the import again.")
	}
	j.step("Connecting sites to their databases", 90)
	j.connectSites(loaded)
	if !j.st.Done["filenotes"] {
		j.warn("The account has a new random password: set one on the Users page.")
		j.warn("A backup file has no DNS records, forwarders, scheduled jobs or FTP logins: add them by hand, or import from the running server.")
		j.pub(func(s *State) { s.Done["filenotes"] = true })
	}
	return nil
}

// loadDumpFolder loads the newest dump of each of the account's databases.
func (j *job) loadDumpFolder(ctx context.Context, dump func(string, io.Reader) error) error {
	type found struct {
		path string
		mod  time.Time
	}
	newest := map[string]found{}
	info, err := os.Stat(j.dumpsPath)
	if err != nil {
		return fmt.Errorf("the databases folder was not found: %w", err)
	}
	root := j.dumpsPath
	if !info.IsDir() {
		root = filepath.Dir(root)
	}
	err = filepath.WalkDir(j.dumpsPath, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return ctx.Err()
		}
		db := dumpIn(filepath.Base(p), j.st.Username)
		if fi, e := d.Info(); e == nil && db != "" && fi.ModTime().After(newest[db].mod) {
			newest[db] = found{p, fi.ModTime()}
		}
		return ctx.Err()
	})
	if err != nil {
		return err
	}
	if len(newest) == 0 {
		j.warn("%s has no dumps named %s_….sql or .sql.gz.", root, j.st.Username)
	}
	for _, f := range newest {
		in, err := os.Open(f.path)
		if err != nil {
			return err
		}
		err = dump(filepath.Base(f.path), in)
		in.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

var (
	wpDefineRe = regexp.MustCompile(`(?m)^\s*define\(\s*['"](DB_NAME|DB_USER|DB_PASSWORD)['"]\s*,\s*(?:'((?:[^'\\]|\\.)*)'|"((?:[^"\\]|\\.)*)")\s*\)`)
	envRe      = regexp.MustCompile(`(?m)^\s*(DB_DATABASE|DB_USERNAME|DB_PASSWORD)\s*=\s*(?:"([^"\n]*)"|'([^'\n]*)'|([^\s#]*))`)
	joomlaRe   = regexp.MustCompile(`(?m)^\s*(?:public|var)\s+\$(db|user|password)\s*=\s*'((?:[^'\\]|\\.)*)'`)
)

type siteDB struct{ name, user, pass string }

// readSiteDB finds the database login in a WordPress, Laravel or Joomla configuration.
func readSiteDB(file, text string) (d siteDB) {
	unq := strings.NewReplacer(`\\`, `\`, `\'`, `'`, `\"`, `"`)
	re := map[string]*regexp.Regexp{"wp-config.php": wpDefineRe, ".env": envRe, "configuration.php": joomlaRe}[file]
	if re == nil {
		return
	}
	for _, m := range re.FindAllStringSubmatch(text, -1) {
		v := strings.Join(m[2:], "")
		if file != ".env" {
			v = unq.Replace(v)
		}
		switch m[1] {
		case "DB_NAME", "DB_DATABASE", "db":
			d.name = v
		case "DB_USER", "DB_USERNAME", "user":
			d.user = v
		case "DB_PASSWORD", "password":
			d.pass = v
		}
	}
	return
}

// connectSites recreates the database users the sites log in with: a backup has no users,
// but each site's own configuration has the name and password.
func (j *job) connectSites(dbs map[string]bool) {
	acct := j.st.Username
	roots := []string{"domains/" + j.st.MainDomain + "/public_html"}
	for _, s := range j.sites {
		if rel := j.docroot(s.Path); rel != "" {
			roots = append(roots, rel)
		}
	}
	seen := map[siteDB]bool{}
	for _, root := range roots {
		dirs := []string{filepath.Join(j.home(), root), filepath.Dir(filepath.Join(j.home(), root))}
		_ = j.tenant.Do(func() error {
			entries, err := os.ReadDir(dirs[0])
			for _, e := range entries {
				if e.IsDir() && len(dirs) < 200 {
					dirs = append(dirs, filepath.Join(dirs[0], e.Name()))
				}
			}
			return err
		})
		for _, dir := range dirs {
			for _, f := range []string{"wp-config.php", ".env", "configuration.php"} {
				text, err := services.ReadTenantFile(j.tenant, filepath.Join(dir, f))
				if err != nil {
					continue
				}
				d := readSiteDB(f, text)
				if d.user == "" || d.pass == "" || seen[d] || !dbs[d.name] {
					continue
				}
				seen[d] = true
				if !strings.HasPrefix(d.user, acct+"_") {
					j.warn("%s in %s logs in to MariaDB as %s, a name this account cannot have here: create a user on the Databases page and put it in the file.", f, strings.TrimPrefix(dir, j.home()+"/"), d.user)
					continue
				}
				if err := services.CreateAccountDBUser(acct, d.user, d.pass); err != nil && !strings.Contains(err.Error(), "already exists") {
					j.warn("%s in %s: the database user %s was not created: %v", f, strings.TrimPrefix(dir, j.home()+"/"), d.user, err)
					continue
				}
				if err := services.GrantAccountDB(acct, d.user, d.name, []string{"ALL"}); err != nil {
					j.warn("%s has no access to %s: %v", d.user, d.name, err)
					continue
				}
				j.count("db_users", 1)
				j.log("Database user %s works again (from %s)", d.user, f)
			}
		}
	}
	for db := range dbs {
		used := false
		for d := range seen {
			used = used || d.name == db
		}
		if !used {
			j.warn("No site configuration was found for the database %s: create its user on the Databases page.", db)
		}
	}
}
