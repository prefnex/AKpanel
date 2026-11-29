# Changelog

All notable changes to AKpanel are listed here. Versions follow [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [v0.4.0] - 2026-11-29

### Added
- **Per-account RAM, CPU, process and disk I/O limits, enforced by the kernel.** Every account
  runs its PHP-FPM in its own cgroup slice (`akpuser-<user>.slice`, one FPM master per PHP version
  as `akpanel-php<ver>-<user>.service`), so a script that asks for more memory than the plan
  allows is stopped by the kernel whatever its php.ini or `.user.ini` says. SSH/SFTP sessions get
  the same caps. Packages gain **Account RAM**, **CPU %** and **Disk I/O MB/s**; existing accounts
  move to their own FPM master on the first start of this release (same socket, no vhost change).
- **Account limits dialog** (Users → gauge button): every limit follows the package unless set to
  a custom value or **Unlimited** for that one account (API: `overrides`, `0` = package, `-1` =
  unlimited). Live disk, RAM and bandwidth usage and OOM kills are shown next to it.
- **Disk, inode and bandwidth limits are enforced.** The panel measures every account every few
  minutes (home, mail and databases; web traffic from the nginx logs) and suspends an account that
  reaches a limit: its sites show the hold page and nothing new can be uploaded or created. The
  owner can still sign in to delete things, and the suspension lifts itself once usage is back
  under (or the plan grows, or a new month starts). Uploads that would not fit are refused up front.
- **Database users and privileges, cPanel style.** A database no longer needs a user; users are
  created separately, can reach several databases, and each grant has its own privileges (all,
  read & write, read only, or any custom set). Grants name exactly one database (`_` is escaped).
- **Exact PHP versions.** PHP → Versions shows the precise release each branch runs, can **hold**
  a branch at its packaged release, and can **build any php.net release** (e.g. 8.3.13, SHA-256
  checked, with every extension the server has enabled compiled from the same source) and switch
  the branch to it — php.ini, pools and sites stay as they are; a build whose extensions do not
  all load is refused, and one that does not start is rolled back. PHP can also be installed **CLI only**, and a
  branch's FPM can be removed while keeping its CLI.
- **New file manager**: drag and drop files or whole folders, multi-file uploads with live
  progress, speed, ETA, cancel and retry; folder tree, breadcrumbs, multi-select with keyboard
  shortcuts, context menu, tabbed code editor, permissions editor, compress/extract, move/copy,
  search inside files, URL downloads, Git clone, light and dark themes.

### Fixed
- Uploads larger than 1 MB failed through `cpanel.<domain>` (nginx default body limit) with no
  progress shown; webmail attachments and phpMyAdmin imports had the same limit.
- Package limits were not applied: new accounts got no disk quota, the client dashboard showed
  invented numbers (database/domain/mailbox caps, bandwidth), and database, mailbox, FTP and
  domain counts were never checked against the plan.
- phpMyAdmin warned that `session.gc_maxlifetime` is lower than its login cookie validity.
- The DNS record and FTP dialogs drew a second focus ring inside the name field.
- The panel felt slow: its ~2 MB of JavaScript was sent uncompressed and re-requested on every
  load, and the client dashboard walked the whole home folder every 30 seconds. Assets are now
  gzip-compressed and hashed chunks cached for a year; usage comes from the periodic measurement.
- The client PHP page offered a memory limit that `.user.ini` could never apply; it now shows
  the plan's cap.

## [v0.3.0] - 2026-11-28

Backups, per-site PHP, a redesigned client portal, and fixes found on a fresh Ubuntu 26.04 VPS
(webmail, mail logins, FTP, phpMyAdmin, certificates). Install on a clean VPS.

### Changed
- **PHP now comes from packages.sury.org on Ubuntu and Debian.** The Launchpad PPA
  (`ppa:ondrej/php`) is frozen and never got Ubuntu 26.04 builds, which is why 26.04 servers
  ended up with the distro PHP only. PHP 7.4 – 8.6 are now installable on Ubuntu 22.04 / 24.04 /
  26.04 LTS and Debian 12 / 13. Existing servers are moved off the old PPA automatically.
- The installer checks what the repository really publishes for the server's release and
  architecture **before** asking, lists those versions, and lets you pick the primary one.
  Non-interactive installs take `AKPANEL_PHP="8.3 8.2"`.
- Releases the repository does not cover (Ubuntu interim, Debian testing) install the distro
  PHP with a clear warning. Non-Ubuntu/Debian systems are refused up front.

### Added
- **Package source** card on PHP → Versions: OS and codename, the source, the versions
  published for this release, the last check, and a **Re-check repository** button with a live log.
- The panel re-checks the repository daily and installs versions the installer could not get
  yet (see below), switching the default to your chosen primary if nobody changed it.
- PHP 8.6.
- Installer tests: `tests/installer/php_repo_unit.sh` (fast) and
  `tests/installer/php_repo_test.sh` (real installs in clean Ubuntu/Debian containers).
- **Per-site PHP version.** Each website can run its own PHP version (client portal: the
  selector on each site card; admin: the site's web stack dialog). The new PHP pool is ready
  before the site switches, the old one is removed only after, and a failed switch keeps the
  old version. Changing an account's version follows the same order and rolls back on failure.
- Roundcube and phpMyAdmin run on their own pinned PHP version (shown on PHP → Versions),
  independent of the server default, and move to another version before theirs is removed.
- The client file manager opens in its own browser tab; a site's **File Manager** button opens
  that site's folder.
- `tests/installer/ftp_test.sh`: real FTP logins against the panel's configuration in clean
  Ubuntu 24.04 / 26.04 and Debian 13 containers.
- **Backup system.** Root manages storage (this server, any S3-compatible service, SFTP) and
  scheduled jobs (every few hours / daily / weekly / monthly) for chosen or all accounts, plus a
  panel & server configuration job. Each backup is one `.tar.zst` archive per account holding the
  files, consistent SQL dumps, mailboxes and settings (sites, DNS, SSL, cron, FTP users), built
  with multi-threaded zstd and low CPU/IO priority and uploaded to every destination in parallel.
  Pick folders, exclude patterns, databases and contents per job; retention keeps the last N per
  account and destination. Restore files (everything or one path), databases and mail from any
  copy, or download the archive. Secrets stay in `/etc/akpanel/secrets`; SFTP host keys are pinned.
- Hosting packages decide what accounts may do with backups: see/download/restore, create their
  own scheduled jobs (on storage root opens to accounts), hourly schedules, max jobs and copies.
  Packages saved before this release keep backups enabled.
- Client portal redesigned on the panel's design system: dashboard, domains, DNS, databases,
  email, FTP, cron, PHP settings and backups.
- `tests/vps/`: fresh-VPS end-to-end checks for services and backups.

### Fixed
- packages.sury.org's CDN can serve a stale `InRelease` for up to an hour after each publish
  ("File has unexpected size … Mirror sync in progress?"). Updates are retried without
  dropping the repository; if it is still syncing the server gets the distro PHP first and the
  panel installs the chosen versions once the mirror settles.
- Old PHP repository entries (wrong suite, stale key) no longer break `apt-get update`.
- **Webmail returned HTTP 500 on PHP 8.5**: Roundcube 1.6.11 declares `array_first()`, which
  PHP 8.5 made a built-in. The panel applies the upstream guard (re-applied after package
  updates) and keeps Roundcube on PHP 8.4 or older when one is installed.
- Webmail single sign-on never loaded its plugin on Debian/Ubuntu (Roundcube reads plugins
  from `/var/lib/roundcube/plugins`), so SSO fell back to the login form.
- **FTP did not start at all**: the panel wrote a `CertFile` option that Debian's
  `pure-ftpd-wrapper` rejects. FTP sub-account folders were created root-owned, so uploads
  failed with 553; sub-account quotas were stored but not applied.
- phpMyAdmin "Access denied for user 'pma'@'127.0.0.1'": the control user existed only for
  `localhost`. phpMyAdmin also showed `127.0.0.1:8085` instead of the panel address.
- **`cpanel.` / `webmail.` subdomains showed "Not secure"**: one service subdomain without DNS
  made the certificate order fall back to the bare domain, and the subdomains were then served
  a certificate that did not list them. Names whose public DNS does not point here are left
  out, uncovered names get their own certificate, and a parent certificate is used only when
  it covers the name. Service vhosts are re-rendered after issuance.
- Security: saving PHP limits in the client portal wrote `.user.ini` as root and then ran
  `chown` on it, so a symlink planted by the account could overwrite and take over any file.
  It is now written as the account (refusing symlinks) and keeps the user's own lines.
- PHP pool changes reload PHP-FPM gracefully instead of restarting it, so other accounts on
  the same version are not interrupted.
- **Mail login failed on Ubuntu 26.04 / Debian 13**: Dovecot 2.4 rejected the panel's 2.3-style
  configuration and fell back to PAM, so no mailbox (webmail, IMAP, POP3) could sign in and LMTP
  bounced incoming mail. The panel now writes the 2.4 dialect when Dovecot 2.4 is installed and
  repairs existing servers on startup.

## [v0.2.1] - 2026-11-27

Fixes PHP installation on new Ubuntu releases and rebuilds the PHP pages. Install on a clean VPS.

### Fixed
- **PHP install on Ubuntu 26.04 and other new releases**: the installer pointed apt at the
  `noble` suite of ondrej/php with the wrong key, which broke `apt-get update` and left the
  server without PHP. The repository is now added only for the server's own release with the
  current signing key; when it has no build, the distro PHP is used instead.
- Unavailable PHP versions and packages (e.g. `php8.4-imap`) are skipped instead of failing
  the whole install; the distro PHP becomes the primary version when 8.3 is not packaged.
- The panel repairs a broken PHP repository entry before every install and explains clearly
  when a version is not available for the OS release.
- Boot deadlock between the DNS and server-settings services (`all goroutines are asleep`).
- Webmail no longer assumes the PHP 8.3 socket.
- OPcache showed as disabled even when loaded.

### Security
- Every PHP endpoint validates the version before building paths under `/etc/php`.
- Install and extension commands are built in the service with validated names instead of a
  shell string from request input; php.ini values are validated per directive.

### PHP pages
- Versions overview with install, per-release package picker (Minimal / WordPress / Laravel)
  and safe removal (blocked while a site or account still uses the version).
- PHP-FPM: start / stop / reload / restart, validated pool form per `pm` mode with presets,
  `php-fpm -t` check with rollback, read-only list of account pools.
- php.ini settings with real controls (presets, switches, timezone search), CLI option, and
  a raw editor with a syntax check and `php.ini.akpanel.bak` backup.
- Extensions can be switched on and off (`phpenmod` / `phpdismod`); IonCube loader installs.

## [v0.2.0] - 2026-11-26

A large release: a new web-server engine with five real modes, a CWP-style vhost template
library, a rebuilt UI, and a full security pass. Install on a clean VPS; there is no in-place
upgrade path from v0.1.0 yet.

### Web servers
- **Five real modes**: `apache`, `nginx`, `nginx_apache`, `nginx_varnish`, `nginx_varnish_apache`.
  Older profile IDs are converted automatically. "Apache only" now really serves 80/443 with TLS.
- **One orchestrator** (`WebStackService`) is the only writer of nginx, Apache and Varnish
  config. Every change is rendered, tested (`nginx -t`, `apache2ctl configtest`, `varnishd -C`),
  reloaded in order, and every file is rolled back if any test or reload fails.
- **Per-domain stack**: each site can pick its backend, PHP handler (PHP-FPM or PHP-CGI with
  suexec) and Varnish, within what the server mode allows.
- **Varnish in the request path**: nginx → Varnish (127.0.0.1:6081) → Apache or nginx origin;
  Varnish no longer listens on 0.0.0.0.
- **Proxy sites**: a domain can proxy to any IP or hostname and port (IPv6 supported).
- **Service subdomains per domain**: `webmail.`, `mail.`, `cpanel.` and `ftp.` are generated for
  every domain (addon and root sites included) and covered by the domain's certificate.
- **Subdomains**: create and delete subdomains under any domain with a custom document root,
  the parent's owner, stack and PHP version, an automatic DNS record and optional AutoSSL.
- **Vhost template library**: 23 built-in templates. Features: force-https, hsts, http2,
  security-headers, cors, block-malicious, timeouts, large uploads, wildcard, noindex, suspend.
  Apps: WordPress (and multisite), Laravel, Symfony, Drupal, Joomla, Magento 2, PrestaShop, SPA.
  You can also create custom templates; editing one rebuilds every domain that uses it and
  rolls back if the test fails.
- **Main Conf**: default templates for new domains (separately for account domains) and
  server-wide PHP-FPM pool settings, with "apply to existing".
- **Base templates**: nginx, Apache, Varnish and PHP-FPM pool templates can be overridden from
  the panel; each pool is checked with `php-fpm -t` before it is kept.
- **Conf editor**: browse and edit `/etc/nginx`, `/etc/apache2`, `/etc/varnish` and
  `/etc/php/*/fpm`. Each save is tested and reloaded, and the old file comes back on failure.
- **System redirects**: `/cpanel`, `/whm`, `/webmail`, `/phpmyadmin` and similar short paths on
  every domain, editable from the panel.
- **Real status page**: versions, listening addresses and processes for every web daemon, plus
  Apache's MPM, modules and live mod_status (the old page showed fixed numbers).
- Per-domain custom directives that survive rebuilds.

### PHP
- One source for the default PHP version (no more hard-coded 8.2/8.3), with separate defaults
  for Nginx/CLI and Apache.
- Per-account PHP version switches the pool, vhosts, database row and the SSH-jail `php` at once.
- Apache sites now run on the account's own pool instead of the shared www-data pool.

### SSL
- Certificate list reads the real SANs from each certificate and shows which service
  subdomains are covered, and who owns the domain.

### Accounts
- Account health check (Linux user, home folder, PHP pool) with a one-click **Repair**.
- Deleting an account now removes its vhosts, service subdomains, DNS zones, mailboxes, PHP-FPM
  pools, databases, MySQL users, FTP accounts and cron jobs. A leftover pool used to stop PHP-FPM
  for every site on that version.

### Security
- Per-server JWT secret with admin/client scopes, expiry and revocation; bcrypt root password.
- Login rate limiting, CSRF origin checks, CSP and HSTS headers, HTTPS-only panel.
- The tenant file manager runs as the tenant (fsuid/fsgid, `O_NOFOLLOW`).
- Fixed SSRF in remote download, argument injection in git clone, and SQL injection in
  database management.
- Cron jobs actually run now (`/etc/cron.d`, as the tenant).
- The web-service control endpoint only accepts web units.

### Interface
- New UI on shadcn/ui and Motion with light and dark themes, a command palette (Ctrl+K) and a
  mobile drawer for both the admin and client portals.
- New dashboard, Websites and New website screens, and pages for everything above.
- About 8k lines of dead legacy components removed.

### Fixes
- The first request after a save no longer gets the old nginx config (the reload now waits for
  the new workers).
- Changing Apache's `Listen` restarts Apache instead of reloading it, which used to crash it.
- `a2enmod` runs before the Apache config test; a failed provisioning step is rolled back.

## [v0.1.0]

First public release.
