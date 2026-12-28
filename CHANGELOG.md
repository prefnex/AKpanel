# Changelog

All notable changes to AKpanel are listed here. Versions follow [Semantic Versioning](https://semver.org/).

## [v0.10.0] - 2026-12-28

On the update from v0.9.1 or older the updates page may still stay on "updating": refresh it after
a minute. The fix is part of this version.

### Added
- **Import from CWP, experimental** (*Accounts → Import from CWP*), one account or many. It was
  tested against a simulated CWP server, not a real one yet: check every site before you switch
  its DNS, and keep the old server until then.
  - From a **running CWP server** over SSH: files, databases with their users, mailboxes and
    messages, forwarders, addon domains and subdomains, DNS records, FTP logins, scheduled jobs,
    certificates and PHP versions. Panel, SSH, FTP, database and mailbox passwords keep working.
    The CWP server is only read, and its login is not stored.
  - From a **CWP backup file or folder** on this server, with database dumps in it or apart.
    Database users are recreated from the sites' own configuration (WordPress, Laravel, Joomla).
  - Importing an account again copies what changed, for the last step before the DNS switch.
  - Each account ends with a list of what still needs attention. Scheduled jobs arrive switched off.
- The installer now sets up what used to need a click in the panel or manual work:
  - **fail2ban** for SSH, panel, mail and FTP sign-ins.
  - **Automatic security updates** (no automatic restart of the server).
  - **Swap**: a 2-4 GB file when the server has less than 900 MB of it and enough free disk.
  - **Disk quotas** on ext4: a full account can no longer write, instead of only being
    suspended afterwards. On Ubuntu cloud kernels the missing quota module is installed, also
    after a kernel update. XFS, containers and other filesystems get a note.
- Running the installer again leaves fail2ban and automatic updates off if you turned them off.

### Changed
- MariaDB's memory and connection limits follow the server's RAM instead of a fixed 192 MB and
  80 connections. Existing servers with 1.7 GB of RAM or more get this with the update, and
  MariaDB restarts once. Your own settings go in `99-zzz-custom.cnf`.

### Fixed
- **AKpanel updates page stayed on "updating"** after the update had finished, when the browser's
  connection hung during the restart, or showed only an error while the panel was restarting. It
  now says that it is waiting, reconnects, and loads the new version. Progress of other
  background tasks (backups, runtimes, mail import) had the same problem.
- An update the panel was stopped in the middle of is reported as failed instead of running forever.
- fail2ban watches mail sign-ins on servers without `/var/log/mail.log` (Debian 12 and 13), and
  SSH sign-ins with OpenSSH 9.8 and later. Failed IMAP/POP3 sign-ins on Dovecot 2.4 count too,
  and the week-long ban for repeat offenders works (it read the wrong log).
- SSL certificates could not be issued on images without `cron`: the installer now installs it.
  Nor when the installer ran from cloud-init, which sets no `HOME`.
- Ubuntu 26.04: the spam filter (`spamass-milter`) did not start.

## [v0.9.1] - 2026-12-28

### Security
Hosting accounts on the same server could reach each other's files, and root. All servers with
accounts of different people should update; existing sites and homes are fixed when the updated
panel starts.
If you edited a site template (*Web Servers → Templates*), reset it or merge the shipped one: an
edited template keeps its old behaviour, and the panel's log says so.

- **Home directories were open to other accounts.** Anyone with SSH, cron or Node.js could read
  another account's site files (`wp-config.php`) by path. Homes are now mode 710.
- **Symlinks to another account's files were served** by nginx and Apache. A link in a site is
  now followed only when its target has the same owner. Links in a site that were created by
  root stop working until they belong to the account (*Fix permissions* does it).
- **`.htaccess` could run PHP as another account**, run scripts as the web server and open
  `server-status`. It is limited to a list of directives; `Options`, `SetHandler`, `AddHandler`
  and some rarely used ones are ignored, and `RewriteRule` cannot reach other PHP sockets.
  Folder listings can no longer be turned on in `.htaccess`.
- **nginx + Apache mode ignored `.htaccess` for many files**: images, PDF, ZIP, TXT, audio and
  video were served by nginx even in folders with a password or `Require all denied`. They now
  go through Apache; only CSS, JavaScript, icons and fonts are still served by nginx.
- **Apache served the contents of `.git`** (`.git/config` can hold an access token). `.git`, `.svn`,
  `.hg` and `.user.ini` are now closed to visitors in every mode.
- **The client portal could take over another account's domain**, change the owner of folders
  outside the home, and write into the web server configuration.
- **Root followed symlinks in homes** on password changes, account repair, backups of chosen
  folders and the Git deploy key page, which exposed or changed system files.
- Database restores run as the account, not as MariaDB's root. An account without a saved
  database password needs one first (*Users → reset password*).
- Mailbox and FTP user names are checked. FTP names always start with the account's name.
- An account can no longer add a domain above or below another account's domain, a public ending
  such as `co.uk`, or a public mail provider such as `gmail.com`.

## [v0.9.0] - 2026-12-28

### Added
- **Server checks before the installer changes anything**: RAM, free disk space, ports used
  by other programs (with the program's name) and outgoing port 25, which many providers
  block. Blocking problems stop the installation; `--force` goes on anyway.

### Fixed
- **Panel unreachable after a "successful" install** on images that ship their own firewall
  rules (Oracle Cloud's `-A INPUT -j REJECT`, a default-drop nftables table). Such rules are
  evaluated before ufw, so `ufw allow` had no effect. The installer and *Security → Firewall*
  now find ufw, firewalld, nftables and iptables (nft and legacy, IPv4 and IPv6), back up the
  rules in `/var/backups/akpanel/firewall`, and remove only the general REJECT/DROP, live and
  in the saved files. Docker, fail2ban and provider rules are kept. firewalld is stopped and
  its open ports move to ufw.
- The real SSH port is opened before the firewall is turned on, instead of always 22.
- Running the installer again no longer changes the root password or replaces the list of
  DNS zones; the zone of the server's own domain keeps its records.
- Hostnames under suffixes such as `co.uk` or `com.eg` get the right DNS zone.
- Debian 13: base packages failed to install because `software-properties-common` no longer
  exists there. It is not needed any more.
- Building from source downloads Go for the server's CPU, in the version `go.mod` asks for.

### Changed
- A step that fails is shown as failed with the reason, and the installer ends with exit code
  1. The final check also looks at firewalls and listening ports, and prints the closed port,
  the reason and the command that fixes it.
- The installer compares the release with `checksums.txt` and refuses to install on a mismatch.
- The installer lists the ports to open in the provider's own firewall (Oracle Security List,
  AWS Security Group), which cannot be seen from inside the server.
- Hostname SSL is requested only when DNS points to this server or a proxy in front of it, so
  a missing record no longer costs up to two minutes. The hostname is looked up in the real
  DNS, not in `/etc/hosts`. A second run keeps a certificate that is still valid.
- The security advisor warns when the firewall is on but another rule blocks before it.

## [v0.8.0] - 2026-12-03

### Added
- **Notifications** (Server → Notifications): the server tells you what happens, by e-mail
  and Telegram.
  - E-mail goes to the contact address (the same admin e-mail as in Server settings) and up
    to 10 more. It is sent as high priority (`X-Priority: 1`, `Importance: High`), as text and
    HTML.
  - Every message is followed until the recipient's mail server accepts it: the page shows
    delivered, retrying or bounced, with the server's answer. If mail does not get through and
    Telegram is on, Telegram says so.
  - Optional SMTP relay (your provider, SES, Brevo, Mailgun…) for servers whose own mail is
    filtered or whose port 25 is blocked. The password never leaves the server and is never
    sent without TLS.
  - Telegram: paste a bot token, send /start to the bot, press *Find* to pick the chat.
  - Events, each can be switched off: a new release, an update starting, finished, failed
    or rolled back, cluster servers updated, a root sign-in to the server panel, sign-ins
    blocked after wrong passwords, a failed backup, a disk 90% full, a cluster server that
    stops answering. *Send test* checks the whole path.

### Changed
- New releases are checked every **5 minutes** (was 6 hours), with conditional requests so
  GitHub's rate limit is not used up. Each new release is announced once.

## [v0.7.1] - 2026-12-03

### Fixed
- **Web terminal refused to connect** ("connection lost or refused") when the browser still
  held an old `ak_session` cookie, for example from before the server was reinstalled
  under the same name. The terminal now checks the panel's own sign-in token first, like
  every other page, and falls back to the cookie. When it does refuse (session ended, too
  many terminals), it now says why in the terminal and in the panel log, instead of only
  showing "connection lost".

## [v0.7.0] - 2026-12-03

### Added
- **Panel self-update** (Server → AKpanel updates):
  - The panel checks the GitHub releases every 6 hours and on demand, and shows when a
    newer release is out, with its release notes (also as a button in the header).
  - Choose what happens with a new release: install it automatically (optionally only
    inside a maintenance window), notify only, or nothing.
  - Installing downloads the bundle for the server's architecture, checks it against the
    release's `checksums.txt` and checks the new binary runs. It keeps the current binary
    and frontend, swaps in the new ones and restarts the panel.
  - If the new panel does not answer and keep answering, the previous version is put back
    and restarted on its own. Every step shows in a task you can watch.
  - On a cluster's primary, the other servers can be brought to the same version, one at
    a time. Database servers of high-availability groups go last, and only while their
    partners are online. A server that fails stops the rollout.
- **Multi-server cluster, phase 1** (Overview → Servers), the base for spreading accounts
  across servers:
  - Any server can start a cluster as its primary. Other AKpanel servers join with a
    one-time join code, which is valid for an hour and only from the IP it was made for.
  - The code also pins the cluster's certificate authority, so a server only joins the
    real primary.
  - Servers talk only over mutual TLS on port 2090, with certificates from the cluster's
    own CA. Only the primary may command a node. The firewall opens the port to the
    cluster's servers only.
  - The primary checks every server every 30 seconds: load, memory, disk, accounts, PHP
    versions and services. It shows each server's status, region and weight, and whether
    it takes new accounts.
  - Servers can be removed from the primary or leave on their own. A primary with no
    servers left can dissolve the cluster.
- **Multi-server cluster, phase 2: accounts spread across servers.**
  - New accounts go to the best server automatically: the most free disk and memory and
    the least load, scaled by each server's weight. They can also go to a server you choose
    (Users → New account → Server).
  - A package can be tied to a region (*Server region*). The primary can keep itself out
    of the list ("Hosts accounts itself").
  - The primary's Users page lists the accounts of every server, with a Server column.
    Every action (limits, package, suspend, password, repair, delete) runs on the
    account's own server, forwarded over the cluster channel to an allow-listed set of
    account endpoints.
  - Packages are copied to a server before it gets an account. Usernames and main domains
    are unique across the whole cluster.
  - An offline server's accounts are listed from the last known list, with a warning.
  - On a node, accounts can only be created from the primary.
  - A customer who signs in on the primary is sent to their own server's panel. The redirect
    happens only after that server confirmed the password, so the primary never reveals
    which accounts exist.

- **Multi-server cluster: DNS replication.**
  - Every server masters the zones of its own accounts and serves all the others as a
    secondary. Zone transfers are signed with a cluster-wide TSIG key (unsigned transfers
    are refused), and masters notify the others, so a change shows up everywhere within
    seconds.
  - Any server of the cluster can be a nameserver for any domain, and zones keep answering
    while the server that owns them is down.
  - The primary builds the zone catalog every 30 seconds and pushes it with the key and
    the list of servers. A config that fails `named-checkconf` is rolled back.
  - Removed accounts and servers drop out of every server. A server that leaves goes back
    to its standalone DNS settings.
  - The Servers page shows zones per server and zones hosted on two servers, with
    "Sync DNS now".

- **High-availability groups, foundations** (Servers → High availability). A group is a
  set of servers that will serve the same websites with exactly the same data.
  - Each group has at least two web servers in one region and a data server.
  - **Files:** JuiceFS on S3-compatible object storage (AWS S3, R2, Wasabi, MinIO), or
    GlusterFS on the members.
  - **Databases:** a primary with replicas (writes on the data server), or one central
    database server. Galera is not offered yet: it copies every database of a server,
    so each server's own panel database would be merged with the others'.
  - The rules are enforced when a group is saved. Bucket keys are stored separately and
    never shown again.
  - Readiness checks per server: online, same PHP versions, web profile and panel
    version, FUSE, disk for the local cache, one region, and an odd number of Galera
    servers.
  - **Build storage** sets up a group's shared files, running each step on its own
    server over the cluster channel, as a task with progress. Every step can be re-run.
    - *JuiceFS:* the JuiceFS 1.4.2 binary is installed after its checksum is verified.
      A metadata store runs on the data server (password protected, append-only, reachable
      from the members only). The bucket is formatted once, and every member mounts it
      with a local cache.
    - *GlusterFS:* one brick per storage member, a volume that replicates across them,
      and client quorum so a split network cannot let two halves write.
    - Each member writes a probe file and must read every other member's before the group
      counts as ready.
    - *Stop storage* keeps the data: it stays in the bucket, and an old brick is kept
      aside when rebuilding.
  - A third storage option: **one dedicated storage server** (NFS) that every web
    server mounts. A fourth database option: **one central database server** that every
    web server connects to.
  - **Build group** now builds the databases and sessions as well:
    - *Primary with replicas:* binary log and GTID on the data server; each replica is
      seeded with a consistent dump and then follows the primary. Only the accounts'
      databases are copied: each server's own panel, webmail and phpMyAdmin databases and
      its database users stay its own, and its local writes use their own GTID domain.
    - *One database server:* MariaDB on the data server, reachable by the members.
    - *Sessions:* a Redis on the data server. Every account gets its own user there,
      limited to its own session keys.
    - All of it travels over the private network. MariaDB listens only on localhost and
      the private address. Firewall rules for the group go to the top of the list,
      because the panel's own hardening denies some of these ports.
    - A build cut off by a panel restart is marked as failed and can be run again.
  - **Accounts in a group** (Users → New account → Server → *Group: …*):
    - The account's home lives on the group's shared files and is mounted at
      `/home/<user>` on every member, with the same UID everywhere.
    - The member that holds the group's databases creates the account in full (files,
      databases, mail, DNS zone, certificate). Every other member creates only what it
      needs to serve the sites (Linux user, PHP pool, vhosts).
    - Its database users are created for every member's private address, and its sites
      use the data server's private address as the database host (shown on the
      customer's Databases page; WordPress, Laravel and the other one-click apps use it).
    - PHP sessions go to the group's Redis (the redis extension is installed for every
      PHP version), or to the shared home when that is not possible. A visitor stays
      signed in whichever server answers.
    - Suspend, unsuspend, password, package, limits and repair apply on every member.
      Delete first releases the shared home on the other members, so their clean-up
      cannot touch the files.
    - The certificate is issued on the account's home member and copied to the others
      over the cluster channel when it changes (every 10 minutes, or *Copy certificates*).
    - The Users page lists a group account once, as *Group: <name>*. A group with
      accounts cannot be taken down.
  - **Visitor distribution with health checks:** every 30 seconds the primary checks each
    web server of a built group (with the group's first domain as Host). The group's
    domains answer with the addresses of the members that are up (round-robin DNS, TTL
    60). A failed server stops getting visitors within about a minute and comes back once
    it answers. If every member fails, the records stay as they are.
  - Cloudflare load balancing as the group's entry is not available yet.
- **Private network between servers** (Servers page): an encrypted WireGuard mesh between
  every server (10.88.0.0/24, UDP 51888). Each server's private key stays on it, and the
  primary hands out addresses and peers. The page shows the last handshake with every
  peer. Only cluster servers can use the interface.
- **Network** (Servers & network → Network): a group's whole network as a node canvas, in
  the order a visitor's request travels: Visitors → DNS → Load balancer → Web servers →
  Files, Databases and Sessions, with the private network underneath.
  - Click a node to open its settings panel: its status in plain words, its options, and a
    **How it works** animation. The animation walks through the request flow: who answers
    DNS, how health checks take a dead server out, how the local GeoIP database picks a
    region, what the Cloudflare edge caches and what it forwards, and how files, replicas
    and sessions are shared. A "who does what" table goes with it.
  - An option is turned on from its animation the first time ("I understand — use this"),
    so every option is understood before it is used.
  - Drag servers from the Servers panel onto DNS, Web servers, Files or Databases. The
    drop checks the server's roles. The same choices are also available as chips in each
    node's panel.
  - Optional nodes are added from **Add nodes**: drag CDN (Cloudflare) or GeoDNS onto the
    canvas, or click them. Remove them with Delete or the trash button in their panel;
    removing GeoDNS turns it off. Which optional nodes are on the canvas is saved with
    the group.
  - **Templates** suggests whole designs from the connected servers and their roles:
    web servers that cover for each other, a dedicated database server, dedicated DNS
    servers, two regions with GeoDNS, and scaling out on object storage. Each template
    says what it would place where, or why it does not fit yet. A template only fills
    the canvas; nothing changes until Save.
  - Nodes that still need something show a warning. GeoDNS while it is off is drawn
    dashed.
  - **Test request** plays a request through the current design, node by node, with a
    caption at each step.
  - Nodes can be moved, and their positions are saved with the group. **Tidy up**
    restores the default layout.
  - The group's domains are set in the Load balancer node. Built groups can still change
    their name, domains and health check.
  - Cloudflare load balancing is explained but marked *not available yet*, matching the
    backend.
- **Automatic data failover** for server groups whose databases run as a primary with
  replicas (Network → Databases node).
  - **One data address.** The sites reach their databases, sessions and JuiceFS file
    index through one name, `akp-data-<group>`. Every server of the group resolves it in
    `/etc/hosts` to the current data server. A failover moves the name; no site's
    configuration changes.
  - **Live copies on every replica.** Each database replica also keeps live copies of
    the session Redis and the JuiceFS metadata Redis. The accounts' database users are
    copied to it every minute, because the `mysql` schema is not replicated.
  - **Every server votes.** Every server of the group runs a failover agent: the web
    servers, the database servers, and a **witness**. The witness is a third server
    outside the group that only votes.
  - **Who may write.** The data server writes only while a majority of the voters
    answers it. After 30 s without a majority, it makes MariaDB read-only and pauses
    metadata writes. Every database server also starts read-only; only the data server's
    agent makes it writable, once it holds that majority.
  - **The takeover.** A replica that cannot reach the data server's database for 60 s
    asks the voters for the next epoch. A voter grants its vote only if it cannot reach
    the data server either. With a majority, the replica:
    - applies what it already received;
    - becomes writable;
    - makes its Redis copies the primaries;
    - tells every server, which then points the data address at it.
  - **The old data server, when it comes back.** It sees the newer epoch, stays
    read-only, and is seeded again from the new data server.
  - **Three voters needed.** Automatic failover is on only with three voters or more.
    With two servers, a dead server and a cut network look the same, so a replica is
    promoted by hand: **Promote** on the Databases node, or **Promote this server** on
    the replica's own panel when the primary panel is the server that is down. AKpanel
    refuses while the old data server's database still answers.
  - **What can be lost.** Replication is asynchronous, so the last second or so of writes
    before a crash can be lost.
  - **Which groups.** The data address is used by groups built with the private network
    on. Groups built before this release keep their old addresses; take them down and
    build them again to get failover.
- **Dedicated DNS servers** (Network → DNS node): choose the servers that answer DNS for
  the whole cluster, the way a DNS provider such as Cloudflare does, instead of every
  server.
  - Only the chosen servers serve the cluster's zones, and the nameserver glue (ns1, ns2)
    points at them: the first server is ns1, the second ns2.
  - Every other server keeps mastering its own zones as a hidden primary. It notifies the
    DNS servers and lets them transfer the zones, but it is no longer a public
    nameserver.
  - GeoDNS answers come from the DNS servers.
  - Each chosen server needs the dns role. With a single DNS server, the panel warns that
    DNS stops when that server is down.
  - Choosing no servers goes back to every server answering. The setting is applied with
    Save or with **Apply to the cluster**, through `POST /api/cluster/dns/servers`.
- Cluster DNS plans received from the primary are checked before use. GeoDNS view names,
  their location matches, zone names, peer addresses and the replication key must have
  their expected form before they reach a file path or `named.conf`.
- **GeoDNS for server groups** (Network → GeoDNS node): visitors are sent to the
  group's web servers in their part of the world.
  - Rules map continents and countries to a region of the group's servers, for example
    "Africa, Europe → Germany" and "US → USA". Country rules win over continents.
    Visitors matching no rule get every healthy server.
  - Every server of the cluster answers the same way. BIND gets one view per location,
    matched with `geoip` ACLs against a country database kept on the server itself
    (`/usr/share/GeoIP`), so lookups never leave the server.
  - The database is DB-IP's free *IP to Country Lite* (CC BY 4.0). It is downloaded when
    the first GeoDNS group is served and refreshed monthly. A MaxMind GeoLite2 or GeoIP2
    country file that is already installed is used instead.
  - The primary turns the rules and each 30-second health round into the answers and
    ships them with the DNS plan. If every server of a region is down, its visitors get
    the healthy servers of the other regions.
  - The default view still holds every zone and answers the server itself and the
    cluster's servers, so zone transfers, NOTIFY and ACME updates behave as before.
    Zones added later are listed in every view right away.
  - GeoDNS needs the health check and web servers in two regions or more. The
    one-region readiness check does not apply to these groups.
  - The cluster's TSIG key and peer list moved to `/etc/bind/named.conf.akpanel-cluster-keys`,
    included at the top of `named.conf`, because a BIND view cannot hold them. Servers
    move over by themselves on the next DNS sync.
- **Cloudflare, reworked** (root: Servers & network → Cloudflare; accounts: their own
  Cloudflare page):
  - *Create the token on Cloudflare* opens Cloudflare's token page with the needed
    permissions already selected.
  - Every domain is listed, including those not on Cloudflare yet. *Add to Cloudflare*
    creates the zone, copies the server's DNS records, proxies the websites (hides the
    server's IP; mail and FTP stay direct), forces HTTPS and sets the SSL mode to match
    the server's certificate. It then shows the two nameservers to set at the registrar.
  - Per-domain proxy switch, cache purge, records, SSL mode, Always HTTPS and
    development mode.
  - While a domain is proxied, the web server takes visitors' real addresses from
    CF-Connecting-IP. That header is trusted only from Cloudflare's published ranges.
- New sidebar section **Servers & network**: Servers, Network, Cloudflare.
- **Server roles:** web, database, storage, mail and DNS, set per server. New accounts
  are only placed on servers with the web role.
- **One UID per account across the cluster:** the primary hands out account UIDs and
  GIDs from 20000 up, free on every server, so files on shared storage keep the same
  owner on every server.

### Fixed
- Suspended accounts' websites stayed online. The hourly permission hardening closed the
  directory that holds the suspension flags, so the web server could not see them. It is
  readable again, and suspended sites show the hold page (503).
- Deleting an account left its Linux group behind (the web server user is a member of
  it), so an account with the same name could not be created again.
- The Cloudflare page stayed empty after connecting a token unless the domains were
  already on Cloudflare. A rejected token now says why.
- The DNS cluster list shipped a made-up example server with a fixed secret, and "sync"
  only marked servers online without copying anything. The example entry is removed on
  upgrade, and sync no longer pretends. Zone replication comes with the server cluster.
- The dashboard's network meter showed made-up numbers (never above 500 KB/s) instead of
  real traffic: a 23 MB/s download read as about 300 KB/s. It now measures the change in
  the interface byte counters between two samples, divided by the real time between them.
  It sums the server's real network cards and leaves out loopback, Docker, bridges, veth,
  tunnels and the cluster's WireGuard interface. Servers with several cards also see the
  rate of each one, and speeds switch to MB/s or GB/s when they are high.

## [v0.6.0] - 2026-12-01

### Added
- **Outgoing mail protection** (Email → Outgoing mail), to keep the server's mail out of
  spam folders and off blacklists:
  - Hourly sending limits per account and per mailbox, plus a cap on recipients per message.
    Past a limit, mail is held back (451) and the sender retries later. The account limit
    comes from the package's *Hourly emails* (now enforced), the account's own limits, or a
    server default.
  - Every message that leaves is checked by SpamAssassin, and spam is refused. Repeated
    spam suspends the account's sending automatically. The root user can suspend or resume
    any account's sending.
  - PHP `mail()` goes through the panel under the same limits and spam check. The new
    `akpanel-sendmail` client identifies the account from the kernel, and the log names the
    script that sent. Hosting accounts can no longer run Postfix's `sendmail` directly.
  - A logged-in mailbox may only send from addresses its account owns (or, in strict mode,
    from its own address and forwarders).
  - Blacklist monitor: the server's IP is checked against ten major DNSBLs every 6 hours.
    It is also shown in the security center, with removal links.
  - The mail queue grouped by sender, with deletion of everything one sender queued.
  - A log of refused and limited mail, for the root user and for each account.
- **Domain authentication** for every mail domain, for the root user and for each account
  (Email → Sending & deliverability). It shows live SPF, DKIM, DMARC, MX, reverse DNS and
  MTA-STS checks, and sets:
  - the DMARC policy, refused until SPF and DKIM pass;
  - MTA-STS with TLS-RPT, publishing `mta-sts.<domain>` with its own certificate and the
    DNS records.
- Outgoing mail limits in the package form and in each account's Limits dialog.

### Security
- Programs on the server could relay mail to any address through port 25 without logging
  in (`permit_mynetworks`), so a hacked site could send spam outside every limit. Relaying
  now needs a login.

### Fixed
- DNS TXT records containing `;` were refused, so DMARC, TLS-RPT and similar records
  could not be added in the DNS editor. TXT values are always quoted, so `;` is allowed
  there now, and quotes and backslashes are refused.

## [v0.5.0] - 2026-11-30

### Security
- **Redis accepted connections without a password, with full rights** (any site's code could read
  or wipe every account's data and write files as the redis user). The ACL file was never
  loaded: stock Ubuntu configs mention it in a comment, which the panel took for an active
  line. Fixed, the `default` user is off, and accounts now get **their own Redis** (Unix socket in
  their home, mode 0700, no TCP port, inside their RAM limit) instead of a shared one where
  SCAN, RANDOMKEY, DBSIZE and INFO revealed other accounts' keys.
- **The panel's internal port (127.0.0.1:2088) accepted requests from any local process.** A
  hosting account's script could bypass the admin IP allowlist and choose its own `X-Real-IP`
  to guess the root password without a rate limit. The port now only accepts the front
  listener (an in-memory secret) and our nginx (a root-only secret snippet), and `X-Real-IP` is
  only believed from them. The sign-in limiter also caps failures per account name across all
  addresses.
- **Changing the SSH port could lock the administrator out** on Ubuntu 22.10+ (socket-activated
  SSH kept listening on 22 while the firewall closed it). The port change now restarts
  `ssh.socket`, checks that the new port really answers and only then closes the old one.
- Panel data (`dns_settings.json` with the Cloudflare token, cluster settings, every account's
  forwarders, auto-replies and zones, the panel database and logs) was readable by hosting
  accounts. It is root-only now, checked at boot and every hour.
- Accounts could see each other's processes and share `/tmp`. Each account's PHP gets a
  private `/tmp`; hiding other users' processes is one click in the security center.
- Legacy PostgreSQL provisioning created a database every other account could connect to; it
  is gone (accounts create isolated PostgreSQL databases themselves).
- Shell commands built from strings (mail usage, gateway lookup, PostgreSQL create/drop) run
  without a shell; root ownership fixes never follow symlinks; client paths are checked through
  symlinked parents of folders that do not exist yet.
- Signing out now survives a panel restart (sessions are stored), password changes, admin
  suspensions and deletions sign the account's browsers out, and password hashes are no longer
  sent to the browser.
- phpMyAdmin and Adminer sign-in links are single-use (the web server can delete them now).
- The unchecked Adminer 4.8.1 download on every start is gone.

### Added
- **Panel access security** (off until you turn it on): two-factor sign-in (TOTP, recovery
  codes, no code reuse) for root and for every account, IP allowlist for the server panel and per
  account, session lifetime and idle timeout, sessions tied to their IP, active sessions with
  sign-out, sign-in history. `akpanel-security-reset` on the server undoes a lockout.
- **Security center:** checks for firewall, brute-force protection, public database ports,
  Redis, SSH, two-factor, updates, process isolation, panel files, kernel hardening and malware,
  with one-click fixes where it is safe.
- **Firewall page:** real rules, blocked addresses, open ports against the rules, presets;
  turning it on always keeps SSH and the panels open. **fail2ban** with jails for SSH, panel
  sign-ins (failed sign-ins are banned at the firewall), mail and repeat offenders.
- **SSH page:** port, root sign-in, password sign-in (refused without a key), attempts, root's
  keys.
- **Malware scanner** (server and per account): web shells, encoded eval, code run from request
  input, reverse shells (PHP, Python, Perl, shell), PHP in images and upload folders, .htaccess
  tricks; optional ClamAV; quarantine and restore; nightly scan.
- **Updates & maintenance:** pending updates with security ones marked, security-only or full
  upgrades (configuration kept, pinned packages untouched, web servers checked afterwards),
  automatic security updates, restart-needed notice, services, disk usage and clean-up.
- **A real terminal:** a root shell on a PTY with xterm.js (tabs, full-screen programs, search,
  links), root only, same-origin, 30-minute idle limit, sessions logged. Replaces the one-command
  terminal.
- Redis page for accounts (start, stop, empty, connection examples).
- **Client panel: domains in their own pages.** Domains (addon), Subdomains, Parked domains (an
  extra domain showing a site, with its own DNS zone and certificate) and Redirects (301/302/307/308,
  exact path or a whole folder, keep the rest of the address, with or without www) plus Force
  HTTPS per domain. Redirect rules are server-level includes, so they work in every web server
  profile (nginx, Apache, hybrid, Varnish) and never block certificate renewal.
- **SSL/TLS page for clients:** certificate state of every domain, a free certificate on request
  (in the background), and installing a custom certificate — checked first (key matches, names the
  domain, not expired) so a bad certificate can no longer stop nginx for every site. The admin
  install path gets the same checks.
- **Email tools for clients:** forwarders (including catch-all), auto-replies with start and end
  dates, email filters (from/to/subject/any header/size → folder, copy, forward, delete, reject,
  mark read), a per-mailbox spam filter (Junk from a score, delete above another), email routing
  (local / remote MX / backup MX) and an email importer that copies a whole mailbox from any IMAP
  server (credentials never on a command line). Filters, spam and auto-reply are one Sieve script
  per mailbox, compiled before it goes live.
- **Applications installer:** WordPress, Joomla, Drupal, Laravel, Symfony and CodeIgniter in one
  step — database and user created, run as the account with the site's PHP version. WordPress
  manager (core / plugin / theme updates, install by slug, activate, delete, maintenance and debug
  mode, admin password, one-click admin login with a two-minute one-time link), Laravel manager
  (artisan commands, .env editor, scheduler, maintenance), Drupal cache and database updates, and a
  clean uninstall. Composer and WP-CLI are installed on first use, checksum-verified.
- **Node.js applications:** Node.js versions from nodejs.org (checksum-verified) installed by the
  administrator; clients run apps as systemd services under their own user and inside their
  resource slice, served through a domain, with start/stop/restart, npm install, npm scripts,
  environment variables and logs.
- **PostgreSQL and MongoDB for clients**, installed on demand by the administrator (Databases &
  runtimes page): databases, users and per-database rights (all / read-write / read-only), other
  accounts can never connect. PostgreSQL opens in Adminer with one click (only this server, only
  the account's databases); MongoDB has a built-in browser (collections, find with filters, insert,
  edit, delete, indexes). MongoDB listens on 127.0.0.1 with authentication and server-side
  JavaScript turned off. One plan database limit counts MySQL, PostgreSQL and MongoDB together.
- **Git version control:** clone public or private repositories (per-account deploy key), pull,
  switch branches, history, a deploy command, and a webhook URL that deploys on every push.
- **Cloudflare:** connect an API token, then manage the domain's DNS records on Cloudflare (with
  the proxy toggle), SSL mode, Always Use HTTPS, development mode, cache purge, and copy the local
  zone to Cloudflare.
- **Fix account issues:** ownership and permissions back to the account, PHP files 640,
  FollowSymLinks → SymLinksIfOwnerMatch and stray AddHandler lines removed from .htaccess.
- The client dashboard shows every tool grouped like the menu.

### Fixed
- **`cpanel.` / `webmail.` / `mail.` / `ftp.` of a new account showed the server's certificate
  ("Not secure").** The account's certificate was requested before its site record existed, so
  the service subdomains were left out of it and never got one of their own. They are now part
  of the first request, and a check every 6 hours gives any service subdomain that is still
  uncovered (DNS not pointing here yet at signup, a failed attempt) a certificate of its own.
- **Wildcard certificates (DNS-01) always failed** with `journal open failed: permission denied`:
  zone files lived in `/etc/bind/zones`, which AppArmor keeps read-only for named. Zones now live
  in `/var/lib/bind/zones`; existing ones are moved on start.
- **DNS record changes made in the panel did not load until named restarted** (`rndc reload`
  refuses a zone that accepts updates). Zone rewrites now go through `rndc freeze` / `thaw`, and
  the SOA serial always rises past the live one so DNS cluster secondaries pick changes up.
- Deleting a DNS zone now also removes its `named.conf.local` stanza.
- phpMyAdmin single sign-on tokens could be used more than once within their two minutes (the
  web server could not delete them); they are now single-use.
- Deleting a domain from the client panel left its site record behind; the client domain list
  now comes from the site records instead of scanning folders, so subdomains under
  `domains/<parent>/` are recognised everywhere (document root, mail, apps).
- Deleting an account also removes its PostgreSQL and MongoDB databases and users, Node.js
  services, Git repositories, installed-application records and Cloudflare token.
- The package's domain limit counted subdomains, so a few subdomains could block adding a
  domain. It now counts the main, addon and parked domains, and the client dashboard shows
  the same number.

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
