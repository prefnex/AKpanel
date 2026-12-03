import { Cloud, Cpu, Database, FileText, Globe, HardDrive, Lock, MapPin, Search, Server, Users, Zap } from 'lucide-react';

// Request-flow scenes for the network designer's explainers (FlowExplainer.jsx).
// nodes: id → { x, y (percent of the stage), label, sub, icon }
// steps: { moves: [[from, to], …] (from === to pulses the node), label(s), kind, text, highlight, down }

export const SCENES = {
  dns: {
    id: 'dns',
    title: 'DNS distribution — who answers "where is shop.com?"',
    intro: 'Before any request reaches a website, the visitor\'s browser must turn the domain into an IP address. In a cluster, every server is a nameserver for every domain, so the answer never depends on one machine.',
    nodes: {
      visitor: { x: 9, y: 50, label: 'Visitor', sub: 'browser', icon: Users },
      resolver: { x: 33, y: 18, label: 'Resolver', sub: 'ISP or 1.1.1.1', icon: Search },
      ns1: { x: 60, y: 18, label: 'ns1 · Server A', sub: 'zone master', icon: Server },
      ns2: { x: 60, y: 82, label: 'ns2 · Server B', sub: 'secondary copy', icon: Server },
      web: { x: 89, y: 50, label: 'Web server', sub: 'the site\'s IP', icon: Globe },
    },
    steps: [
      { moves: [['visitor', 'resolver']], label: 'shop.com?', text: 'The browser asks its resolver (the internet provider\'s, or a public one like 1.1.1.1) for the address of shop.com.' },
      { moves: [['resolver', 'ns1']], label: 'A shop.com?', text: 'The resolver asks one of the domain\'s nameservers. Here, every server of the cluster is a nameserver for every zone.' },
      { moves: [['ns1', 'ns2']], label: 'NOTIFY + copy', kind: 'sync', text: 'Records are edited on the server that hosts the account (the zone master). It tells the other servers right away, and they pull the change, signed with the cluster\'s private key.' },
      { moves: [['resolver', 'ns2']], label: 'ns1 silent → ns2', down: ['ns1'], text: 'If ns1 does not answer, the resolver simply asks ns2. ns2 holds the same copy, so the domain keeps resolving while a server is down.' },
      { moves: [['ns2', 'resolver']], label: '203.0.113.10', kind: 'answer', down: ['ns1'], text: 'The nameserver answers with the website\'s IP address and how long to remember it (the TTL).' },
      { moves: [['resolver', 'visitor']], label: '203.0.113.10', kind: 'answer', text: 'The resolver passes the answer back and caches it, so the next visitors on that network get it at once.' },
      { moves: [['visitor', 'web']], label: 'GET /', text: 'The browser connects to that address. DNS has done its job: it is not on the path of the request any more.' },
    ],
    roles: [
      ['Resolver', 'Not yours: the visitor\'s provider. It asks, then caches the answer for the TTL.'],
      ['Zone master', 'The server hosting the account. Every DNS change is made there.'],
      ['Every other server', 'Keeps a signed copy of every zone (secondary) and answers the same.'],
      ['Primary panel', 'Keeps the list of which server masters which zone and sends it to all.'],
    ],
    notes: [
      'Always on in a cluster: there is nothing to turn on.',
      'Point the domain\'s nameservers (ns1, ns2…) at two or more servers of the cluster.',
    ],
  },

  'dns-dedicated': {
    id: 'dns-dedicated',
    title: 'Dedicated DNS servers — like a DNS provider',
    intro: 'Instead of every server answering DNS, you choose the servers that do — the way Cloudflare answers for your domains while your sites run elsewhere. The other servers keep their zones as hidden primaries: they send every change to the DNS servers but are not public nameservers.',
    nodes: {
      visitor: { x: 9, y: 50, label: 'Visitor', sub: 'browser', icon: Users },
      resolver: { x: 30, y: 50, label: 'Resolver', sub: 'ISP or 1.1.1.1', icon: Search },
      dns1: { x: 56, y: 22, label: 'ns1 · DNS server', sub: 'answers everyone', icon: Server },
      dns2: { x: 56, y: 78, label: 'ns2 · DNS server', sub: 'same copy', icon: Server },
      web: { x: 88, y: 22, label: 'Web server', sub: 'hidden primary', icon: Globe },
      web2: { x: 88, y: 78, label: 'Web server 2', sub: 'hidden primary', icon: Globe },
    },
    steps: [
      { moves: [['web', 'dns1'], ['web', 'dns2']], labels: ['NOTIFY + copy', ''], kind: 'sync', text: 'An account\'s DNS is edited on the server that hosts it. That server only tells the DNS servers, which pull the change, signed with the cluster\'s key.' },
      { moves: [['visitor', 'resolver']], label: 'shop.com?', text: 'A visitor\'s resolver needs the address of shop.com.' },
      { moves: [['resolver', 'dns1']], label: 'A shop.com?', text: 'The domain\'s nameservers (ns1, ns2) point at the DNS servers only, so that is where the question goes.' },
      { moves: [['dns1', 'resolver']], label: '203.0.113.10', kind: 'answer', text: 'The DNS server answers from its copy — the web servers never see DNS traffic.' },
      { moves: [['resolver', 'dns2']], label: 'ns1 silent → ns2', down: ['dns1'], text: 'With two DNS servers, the resolver asks the other one when one is down. With only one, DNS stops when it stops: choose two.' },
      { moves: [['resolver', 'visitor']], label: '203.0.113.10', kind: 'answer', down: ['dns1'], text: 'The answer goes back to the visitor, who then connects to the web server directly.' },
    ],
    roles: [
      ['DNS servers', 'The only public nameservers: hold a copy of every zone of the cluster; ns1/ns2 point at them.'],
      ['Other servers', 'Hidden primaries of their own zones: they notify the DNS servers and allow their transfers.'],
      ['Primary panel', 'Keeps the zone list, sends each server its part, and points ns1/ns2 at the DNS servers.'],
    ],
    notes: [
      'This is cluster-wide: it applies to every domain, not only this group.',
      'Choose two DNS servers, ideally in different places; the first is ns1, the second ns2.',
      'GeoDNS answers come from the DNS servers too.',
    ],
  },

  lb: {
    id: 'lb',
    title: 'Load balancer — spreading visitors over the web servers',
    intro: 'A group has two or more web servers running the same sites. The load balancer decides which addresses a domain answers with, and takes a server out when it stops answering.',
    nodes: {
      checker: { x: 50, y: 12, label: 'Primary panel', sub: 'health checker', icon: Cpu },
      dns: { x: 42, y: 62, label: 'Nameservers', sub: 'every server', icon: Search },
      visitor: { x: 9, y: 62, label: 'Visitors', sub: 'browsers', icon: Users },
      web1: { x: 88, y: 22, label: 'Web 1', sub: 'up', icon: Server },
      web2: { x: 88, y: 52, label: 'Web 2', sub: 'up', icon: Server },
      web3: { x: 88, y: 84, label: 'Web 3', sub: '', icon: Server },
    },
    steps: [
      { moves: [['checker', 'web1'], ['checker', 'web2'], ['checker', 'web3']], labels: ['GET /', '', ''], text: 'Every 30 seconds the primary asks each web server of the group for the health-check path, as the group\'s first domain.' },
      { moves: [['web1', 'checker'], ['web2', 'checker']], labels: ['200', '200'], kind: 'answer', down: ['web3'], text: 'Web 1 and Web 2 answer (any status below 500 counts as up). Web 3 times out: it is down.' },
      { moves: [['checker', 'dns']], label: 'A = web1, web2', kind: 'sync', down: ['web3'], text: 'The primary rewrites the domains\' A records to the healthy servers only, with a 60-second TTL. The change reaches every nameserver.' },
      { moves: [['visitor', 'dns']], label: 'shop.com?', down: ['web3'], text: 'A visitor\'s resolver asks for shop.com…' },
      { moves: [['dns', 'visitor']], label: 'web1, web2', kind: 'answer', down: ['web3'], text: '…and gets both healthy addresses, in a changing order.' },
      { moves: [['visitor', 'web1'], ['visitor', 'web2']], labels: ['visitor A', 'visitor B'], down: ['web3'], text: 'Each browser picks one address, so visitors spread over the servers. Web 3 gets nobody until it answers the health check again; then it is put back automatically.' },
    ],
    roles: [
      ['Primary panel', 'Checks every web server every 30 s and rewrites the records.'],
      ['Nameservers', 'Answer with the healthy servers only (round-robin, TTL 60 s).'],
      ['Web servers', 'Serve the same sites from the shared files and databases; answer the check path.'],
      ['Browser', 'Picks one of the addresses, and tries the next if one fails.'],
    ],
    notes: [
      'A dead server stops getting visitors within about a minute (check interval + TTL).',
      'If every server fails at once the records are left as they are: a slow site is better than none.',
      'The check path should be a cheap page that fails when the site is broken (for example /health).',
    ],
  },

  geo: {
    id: 'geo',
    title: 'Geolocation routing (GeoDNS) — the nearest servers for each visitor',
    intro: 'With the load balancer on and web servers in more than one region, every nameserver answers each visitor with the group\'s servers in their part of the world. The decision is made by a GeoIP database stored on the server itself.',
    nodes: {
      eg: { x: 9, y: 22, label: 'Visitor · Cairo', sub: 'IP 41.33.x.x', icon: Users },
      us: { x: 9, y: 80, label: 'Visitor · New York', sub: 'IP 98.11.x.x', icon: Users },
      ns: { x: 46, y: 52, label: 'Nameserver', sub: 'any cluster server', icon: Search },
      geodb: { x: 46, y: 12, label: 'GeoIP database', sub: 'local file · µs lookup', icon: MapPin },
      eu: { x: 88, y: 22, label: 'Servers · Germany', sub: 'rule: Africa, Europe', icon: Server },
      usg: { x: 88, y: 80, label: 'Servers · USA', sub: 'rule: North America', icon: Server },
    },
    steps: [
      { moves: [['eg', 'ns']], label: 'shop.com?', text: 'A visitor in Cairo asks for shop.com. The nameserver sees the IP the question comes from: the visitor\'s resolver, usually in the same country.' },
      { moves: [['ns', 'geodb']], label: '41.33.x.x ?', text: 'The nameserver (BIND) looks that IP up in a GeoIP database: a file on the server that maps IP ranges to country and continent. Nothing leaves the server, and a lookup takes microseconds.' },
      { moves: [['geodb', 'ns']], label: 'EG · Africa', kind: 'answer', text: 'Answer: Egypt, in Africa. Country rules are checked first, then continents; your rule says Africa → the servers in Germany.' },
      { moves: [['ns', 'eg']], label: 'Germany IPs', kind: 'answer', text: 'The nameserver answers with the healthy web servers in Germany only. The health checks still decide which of them are up.' },
      { moves: [['eg', 'eu']], label: 'GET /', text: 'The visitor connects to Germany: fewer kilometres, faster pages.' },
      { moves: [['us', 'ns'], ['ns', 'geodb']], labels: ['shop.com?', '98.11.x.x ?'], text: 'The same question from New York goes through the same lookup…' },
      { moves: [['geodb', 'ns'], ['ns', 'us']], labels: ['US · N. America', 'USA IPs'], kind: 'answer', text: '…finds the United States, and gets the servers in the USA.' },
      { moves: [['us', 'usg']], label: 'GET /', down: ['eu'], text: 'If every server of a region goes down, its visitors get the healthy servers of the other regions within about a minute. Visitors matching no rule always get every healthy server.' },
    ],
    roles: [
      ['GeoIP database', 'A local file (IP range → country, continent): DB-IP\'s free country database, refreshed monthly, or your own MaxMind file.'],
      ['Every nameserver', 'BIND with one view per location: the same answers on every server of the cluster.'],
      ['Primary panel', 'Turns the rules and the last health check into those answers and sends them to every server.'],
      ['Load balancer', 'Health checks every 30 s: only servers that answer are handed out.'],
    ],
    notes: [
      'Works only with the load balancer on: location picks the region, health checks pick the servers.',
      'The group\'s web servers must be in two regions or more (set each server\'s region on the Servers page).',
      'Files and database writes still go to the data server\'s region: object storage with a local cache suits this best.',
      'Accuracy is by country; a visitor using a far-away DNS resolver or VPN is placed where that resolver is.',
    ],
  },

  cdn: {
    id: 'cdn',
    title: 'CDN (Cloudflare) — who does what, and how a request travels',
    intro: 'With a CDN, visitors never connect to your servers directly: they reach a Cloudflare city near them, which answers from its cache or fetches the page from your servers.',
    nodes: {
      visitor: { x: 9, y: 55, label: 'Visitor', sub: 'browser', icon: Users },
      cfdns: { x: 34, y: 14, label: 'Cloudflare DNS', sub: 'nameservers', icon: Search },
      edge: { x: 46, y: 62, label: 'Cloudflare edge', sub: 'nearest city · cache', icon: Cloud },
      origin: { x: 88, y: 55, label: 'Your web servers', sub: 'origin · IP hidden', icon: Server },
    },
    steps: [
      { moves: [['visitor', 'cfdns']], label: 'shop.com?', text: 'The domain\'s nameservers are Cloudflare\'s. Asked for shop.com, they answer with a Cloudflare address, never your server\'s.' },
      { moves: [['cfdns', 'visitor']], label: 'Cloudflare IP', kind: 'answer', text: 'It is the same address everywhere in the world (anycast): the internet routes each visitor to the closest Cloudflare city.' },
      { moves: [['visitor', 'edge']], label: 'GET /logo.png', text: 'The request lands on that city\'s edge server. HTTPS ends there, and attacks and bad bots are filtered.' },
      { moves: [['edge', 'edge']], label: 'cache hit', text: 'Images, CSS and scripts already cached in that city are sent back at once. Your servers never see the request.' },
      { moves: [['edge', 'visitor']], label: 'logo.png', kind: 'answer', text: 'The visitor gets the file from a few milliseconds away.' },
      { moves: [['visitor', 'edge']], label: 'GET /cart', text: 'Pages that differ per visitor (cart, login, admin) are not cached…' },
      { moves: [['edge', 'origin']], label: 'GET /cart', text: '…so the edge forwards them to your servers. With a group, it is sent to one of the healthy web servers chosen by the load balancer.' },
      { moves: [['origin', 'edge'], ['edge', 'visitor']], labels: ['HTML', ''], kind: 'answer', text: 'The page goes back through the edge to the visitor. Cacheable files are kept at the edge for the next visitors.' },
    ],
    roles: [
      ['Cloudflare DNS', 'Answers with Cloudflare\'s addresses; hides your servers\' IPs.'],
      ['Cloudflare edge', 'HTTPS, cache, attack filtering, the closest city to each visitor.'],
      ['Your web servers', 'The origin: run PHP, read files and databases, for anything not cached.'],
      ['AKpanel', 'Creates the zone, copies the records, turns the proxy on and forces HTTPS (Cloudflare page).'],
    ],
    notes: [
      'Turned on per domain from the Cloudflare page, with the server\'s or the account\'s Cloudflare key.',
      'A CDN and the load balancer work together: Cloudflare in front, healthy web servers behind.',
    ],
  },

  web: {
    id: 'web',
    title: 'Web servers — what one server does with a request',
    intro: 'Every web server of a group runs the same sites. Whichever one gets the request, it reads the same files, the same database and the same sessions, so the visitor sees the same site.',
    nodes: {
      visitor: { x: 9, y: 50, label: 'Visitor', sub: 'browser', icon: Users },
      web: { x: 40, y: 50, label: 'Web server', sub: 'nginx + PHP-FPM', icon: Server },
      files: { x: 86, y: 14, label: 'Shared files', sub: 'same on every server', icon: HardDrive },
      db: { x: 86, y: 50, label: 'Database', sub: 'primary', icon: Database },
      redis: { x: 86, y: 86, label: 'Sessions', sub: 'Redis', icon: Zap },
    },
    steps: [
      { moves: [['visitor', 'web']], label: 'GET /product/7', text: 'The load balancer sent this visitor to this web server.' },
      { moves: [['web', 'files']], label: 'index.php', text: 'The site\'s code and uploads come from the shared storage, mounted at the same path on every web server.' },
      { moves: [['web', 'db'], ['web', 'redis']], labels: ['SELECT …', 'session?'], text: 'PHP queries the group\'s database and reads the visitor\'s session from the shared Redis.' },
      { moves: [['db', 'web'], ['redis', 'web']], labels: ['rows', 'user 42'], kind: 'answer', text: 'Both answer over the private network between the servers.' },
      { moves: [['web', 'visitor']], label: 'HTML', kind: 'answer', text: 'The page goes back. The next request may land on another web server and get exactly the same result.' },
    ],
    roles: [
      ['Web servers', 'Run nginx/Apache and PHP for the group\'s sites. Two or more; in one region unless GeoDNS is on.'],
      ['Shared files', 'See "File storage".'],
      ['Database', 'See "Databases".'],
      ['Sessions', 'See "Sessions".'],
    ],
    notes: [
      'Every web server needs the web role, the same PHP versions and the same web server profile.',
      'Keep a group\'s servers in one region unless you use GeoDNS: files and databases need short round trips, and writes always go to the data server\'s region.',
    ],
  },

  'storage-juicefs': {
    id: 'storage-juicefs',
    title: 'File storage: object storage (S3) via JuiceFS',
    intro: 'The files live once, in an S3-compatible bucket. Each web server mounts the bucket as a normal folder and keeps a local cache of what it reads.',
    nodes: {
      web1: { x: 10, y: 24, label: 'Web 1', sub: 'local cache', icon: Server },
      web2: { x: 10, y: 78, label: 'Web 2', sub: 'local cache', icon: Server },
      meta: { x: 50, y: 14, label: 'File index', sub: 'Redis on data server', icon: FileText },
      bucket: { x: 88, y: 52, label: 'S3 bucket', sub: 'the only copy', icon: HardDrive },
    },
    steps: [
      { moves: [['web1', 'bucket']], label: 'photo.jpg chunks', text: 'A customer uploads photo.jpg on Web 1. The file is cut into chunks that go to the bucket.' },
      { moves: [['web1', 'meta']], label: 'new file', kind: 'sync', text: 'Its name, size and chunk list go to the file index on the data server.' },
      { moves: [['web2', 'meta']], label: 'ls uploads/', text: 'Web 2 lists the folder a moment later: the index already has photo.jpg.' },
      { moves: [['web2', 'bucket']], label: 'read chunks', text: 'Web 2 reads the chunks from the bucket once and keeps them in its local cache…' },
      { moves: [['web2', 'web2']], label: 'from cache', text: '…so the next reads are as fast as a local disk.' },
    ],
    roles: [
      ['S3 bucket', 'Holds the files (AWS, Wasabi, Backblaze, MinIO…). Durable and as large as you need.'],
      ['Data server', 'Runs the file index (metadata).'],
      ['Web servers', 'Mount the bucket and cache what they read (the cache size you choose).'],
    ],
    notes: ['Best for many servers and large sites. Needs the bucket URL and its access keys.'],
  },

  'storage-glusterfs': {
    id: 'storage-glusterfs',
    title: 'File storage: replicated (GlusterFS)',
    intro: 'Each chosen web server keeps a full copy of the files. A write is copied to every copy before it completes.',
    nodes: {
      web1: { x: 12, y: 50, label: 'Web 1', sub: 'full copy', icon: Server },
      web2: { x: 82, y: 18, label: 'Web 2', sub: 'full copy', icon: Server },
      web3: { x: 82, y: 82, label: 'Web 3', sub: 'full copy', icon: Server },
    },
    steps: [
      { moves: [['web1', 'web1']], label: 'upload photo.jpg', text: 'A customer uploads photo.jpg on Web 1.' },
      { moves: [['web1', 'web2'], ['web1', 'web3']], labels: ['copy', 'copy'], kind: 'sync', text: 'The write is sent to every server keeping a copy, over the private network…' },
      { moves: [['web2', 'web1'], ['web3', 'web1']], labels: ['done', 'done'], kind: 'answer', text: '…and completes when they all have it.' },
      { moves: [['web2', 'web2']], label: 'read locally', down: ['web3'], text: 'Reads come from the local copy. If Web 3 dies, the others still have everything; it catches up when it returns.' },
    ],
    roles: [
      ['Storage servers', 'Web servers of the group with the storage role; each keeps a full copy.'],
    ],
    notes: ['Use three copies: with two, a network split can leave them disagreeing.', 'No outside service needed; writes are a little slower than local disk.'],
  },

  'storage-nfs': {
    id: 'storage-nfs',
    title: 'File storage: one storage server (NFS)',
    intro: 'One server keeps the files; every web server mounts its folder over the private network.',
    nodes: {
      web1: { x: 12, y: 24, label: 'Web 1', sub: 'mounts', icon: Server },
      web2: { x: 12, y: 78, label: 'Web 2', sub: 'mounts', icon: Server },
      st: { x: 84, y: 50, label: 'Storage server', sub: 'the only copy', icon: HardDrive },
    },
    steps: [
      { moves: [['web1', 'st']], label: 'write photo.jpg', text: 'Web 1 writes the upload straight to the storage server.' },
      { moves: [['web2', 'st']], label: 'read photo.jpg', text: 'Web 2 reads the same file from the same place.' },
      { moves: [['web1', 'st'], ['web2', 'st']], labels: ['?', '?'], kind: 'fail', down: ['st'], text: 'If the storage server stops, every site of the group stops with it: back it up.' },
    ],
    roles: [['Storage server', 'Has the storage role and keeps every file.'], ['Web servers', 'Mount its folder.']],
    notes: ['Simplest and fast, but a single point of failure.'],
  },

  'db-replica': {
    id: 'db-replica',
    title: 'Databases: primary with replicas',
    intro: 'One server (the data server) takes every query; each replica keeps a live copy of the accounts\' databases, ready to take over.',
    nodes: {
      web1: { x: 10, y: 24, label: 'Web 1', icon: Server },
      web2: { x: 10, y: 78, label: 'Web 2', icon: Server },
      primary: { x: 50, y: 50, label: 'Primary', sub: 'data server', icon: Database },
      r1: { x: 88, y: 22, label: 'Replica 1', sub: 'live copy', icon: Database },
      r2: { x: 88, y: 80, label: 'Replica 2', sub: 'live copy', icon: Database },
    },
    steps: [
      { moves: [['web1', 'primary'], ['web2', 'primary']], labels: ['INSERT order', 'SELECT …'], text: 'Every web server sends its queries to the primary over the private network.' },
      { moves: [['primary', 'r1'], ['primary', 'r2']], labels: ['binlog', 'binlog'], kind: 'sync', text: 'The primary streams each change to the replicas, which apply it within a fraction of a second.' },
      { moves: [['r1', 'r1']], label: 'takes over', down: ['primary'], text: 'If the primary is lost, a replica takes over: automatically when the group has a witness (three voters), else by hand with one click.' },
    ],
    roles: [['Primary (data server)', 'Takes all writes and reads.'], ['Replicas', 'Database role; keep a live copy, with the sessions and the file index.']],
    notes: ['Needs at least one replica besides the data server.', 'Replication is asynchronous: a failover can lose the last second or so of writes.'],
  },

  'db-failover': {
    id: 'db-failover',
    title: 'Automatic data failover — who decides, and how two writers are avoided',
    intro: 'The sites reach their data by one name (akp-data-…) that every server resolves to the data server. When the data server dies, a replica takes over and the name moves to it. Three voters decide together, so a cut network never leaves two servers writing.',
    nodes: {
      web: { x: 10, y: 50, label: 'Web servers', sub: 'akp-data-… →', icon: Server },
      data: { x: 45, y: 18, label: 'Data server', sub: 'MariaDB + Redis', icon: Database },
      rep: { x: 45, y: 82, label: 'Replica', sub: 'live copy', icon: Database },
      wit: { x: 86, y: 50, label: 'Witness', sub: 'only votes', icon: Users },
    },
    steps: [
      { moves: [['web', 'data'], ['data', 'rep']], labels: ['queries', 'binlog'], text: 'Normally the web servers write to the data server, which streams every change to the replica (and copies the sessions and the file index).' },
      { moves: [['data', 'rep'], ['data', 'wit']], labels: ['lease', 'lease'], kind: 'sync', text: 'The data server checks every few seconds that a majority of the group (itself, the replica, the witness) answers it. That is its lease to write.' },
      { moves: [['rep', 'data'], ['wit', 'data']], labels: ['?', '?'], kind: 'fail', down: ['data'], text: 'The data server dies. The replica and the witness both stop reaching its database.' },
      { moves: [['data', 'data']], label: 'read-only', down: ['data'], text: 'If it is only cut off (not dead), it loses its lease after 30 s and makes itself read-only, before anyone may take over.' },
      { moves: [['rep', 'wit']], label: 'vote?', text: 'After 60 s the replica asks the witness for its vote. The witness agrees only because it cannot reach the data server either: 2 of 3 is a majority.' },
      { moves: [['rep', 'rep']], label: 'promoted', down: ['data'], text: 'The replica applies what it already received, becomes writable, makes its session and file-index copies the primaries, and tells every server.' },
      { moves: [['web', 'rep']], label: 'akp-data-… → replica', kind: 'answer', down: ['data'], text: 'Every server points the data name at the new data server. The sites carry on: their configuration never changed.' },
      { moves: [['rep', 'data']], label: 'seed again', kind: 'sync', text: 'When the old data server comes back, it sees the newer epoch, stays read-only, and is seeded again from the new one: it is the replica now.' },
    ],
    roles: [
      ['Data server', 'Writes only while a majority of the group answers it (its lease).'],
      ['Replica', 'Takes over after 60 s without the data server, with a majority of votes.'],
      ['Witness', 'A third server (it can be very small) that only votes. Without it, two servers cannot tell a dead server from a cut network.'],
      ['Web servers', 'Also vote, and resolve akp-data-… to the current data server.'],
    ],
    notes: [
      'Automatic only with three voters or more; with two, a replica is promoted by hand (one click, when the data server is really down).',
      'Replication is asynchronous: the last second or so of writes before a crash can be lost.',
      'If the data server and the panel are the same server, the panel is down too: the sites keep running, the panel comes back as a replica.',
      'Files on one NFS server have no failover; S3 (JuiceFS) does.',
    ],
  },

  'db-single': {
    id: 'db-single',
    title: 'Databases: one database server',
    intro: 'All the group\'s databases on one server; the web servers connect to it. No copies.',
    nodes: {
      web1: { x: 12, y: 24, label: 'Web 1', icon: Server },
      web2: { x: 12, y: 78, label: 'Web 2', icon: Server },
      db: { x: 84, y: 50, label: 'Database server', sub: 'data server', icon: Database },
    },
    steps: [
      { moves: [['web1', 'db'], ['web2', 'db']], labels: ['queries', 'queries'], text: 'Every web server queries the same database server.' },
      { moves: [['db', 'web1'], ['db', 'web2']], labels: ['rows', 'rows'], kind: 'answer', text: 'Simple and consistent.' },
      { moves: [['web1', 'db']], label: '?', kind: 'fail', down: ['db'], text: 'If it stops, the sites stop: keep backups.' },
    ],
    roles: [['Data server', 'Database role; holds every database of the group.']],
    notes: ['Good to start with; switch to replicas later by taking the group down and rebuilding.'],
  },

  sessions: {
    id: 'sessions',
    title: 'Sessions — staying signed in on any server',
    intro: 'Logins and carts are kept in a Redis shared by the whole group (on the data server), not on the web server that created them.',
    nodes: {
      visitor: { x: 9, y: 50, label: 'Visitor', icon: Users },
      web1: { x: 46, y: 18, label: 'Web 1', icon: Server },
      web2: { x: 46, y: 82, label: 'Web 2', icon: Server },
      redis: { x: 88, y: 50, label: 'Shared Redis', sub: 'data server', icon: Zap },
    },
    steps: [
      { moves: [['visitor', 'web1']], label: 'log in', text: 'The visitor signs in; the load balancer sent them to Web 1.' },
      { moves: [['web1', 'redis']], label: 'save session', kind: 'sync', text: 'Web 1 stores the session in the shared Redis.' },
      { moves: [['visitor', 'web2']], label: 'next page', text: 'The next click lands on Web 2…' },
      { moves: [['web2', 'redis'], ['redis', 'web2']], labels: ['session?', 'user 42'], text: '…which reads the same session…' },
      { moves: [['web2', 'visitor']], label: 'still signed in', kind: 'answer', text: '…so the visitor is still signed in, with the same cart.' },
    ],
    roles: [['Data server', 'Runs the shared Redis, one database per account, password-protected.']],
    notes: ['Set up automatically when the group is built.'],
  },

  wg: {
    id: 'wg',
    title: 'Private network — how the servers talk to each other',
    intro: 'Files, database queries and sessions travel between servers over an encrypted WireGuard network (interface akp0, 10.88.0.0/24), never in clear over the internet.',
    nodes: {
      web: { x: 12, y: 50, label: 'Web 1', sub: '10.88.0.2', icon: Server },
      tunnel: { x: 50, y: 50, label: 'WireGuard', sub: 'UDP 51888 · encrypted', icon: Lock },
      db: { x: 88, y: 22, label: 'Data server', sub: '10.88.0.1', icon: Database },
      st: { x: 88, y: 80, label: 'Storage', sub: '10.88.0.3', icon: HardDrive },
    },
    steps: [
      { moves: [['web', 'tunnel']], label: 'SELECT …', text: 'Web 1 sends a query to the data server\'s private address.' },
      { moves: [['tunnel', 'db']], label: 'encrypted', kind: 'sync', text: 'It is encrypted with the two servers\' keys and sent over the internet; only cluster servers can read it.' },
      { moves: [['web', 'tunnel'], ['tunnel', 'st']], labels: ['read file', 'encrypted'], text: 'File reads and sessions take the same path.' },
    ],
    roles: [['Every server', 'Has a key; talks to the others on 10.88.0.x.'], ['Primary panel', 'Hands out the keys and peer list (Servers page).']],
    notes: ['Turn it on from the Servers page before building a group.'],
  },
};
