package services

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// MongoDB for hosting accounts. Databases and users are named <account>_<suffix>; users
// live in the admin database with roles limited to the account's databases. The panel
// talks to MongoDB as its own administrator through mongosh, and only ever on databases
// whose name carries the account prefix. Server-side JavaScript is disabled in mongod.conf,
// so filters typed in the browser cannot run code.

var (
	mongoNameRe = regexp.MustCompile(`^[a-z0-9_]{1,60}$`)
	mongoCollRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,120}$`)
)

func mongoName(account, suffix, what string) (string, error) {
	suffix = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(suffix)), account+"_")
	name := account + "_" + suffix
	if suffix == "" || !mongoNameRe.MatchString(name) {
		return "", fmt.Errorf("%s names use a–z, 0–9 and _ only", what)
	}
	return name, nil
}

func mongoOwns(account, name string) bool {
	return mongoNameRe.MatchString(name) && strings.HasPrefix(name, account+"_")
}

func requireMongo() error {
	if !MongoInstalled() {
		return fmt.Errorf("MongoDB is not installed on this server")
	}
	return nil
}

// MongoDatabase is one database of the account.
type MongoDatabase struct {
	Name        string   `json:"name"`
	SizeMB      float64  `json:"size_mb"`
	Collections int      `json:"collections"`
	Users       []MGrant `json:"users"`
}

// MGrant is a user's role on a database.
type MGrant struct {
	User string `json:"user"`
	Role string `json:"role"` // dbOwner | readWrite | read
}

// MongoUser is one user of the account.
type MongoUser struct {
	Name  string  `json:"name"`
	Roles []MRole `json:"roles"`
}

// MRole is a role a user has on one database.
type MRole struct {
	DB   string `json:"db"`
	Role string `json:"role"`
}

// MongoOverview is the account's MongoDB state.
type MongoOverview struct {
	Installed bool            `json:"installed"`
	Databases []MongoDatabase `json:"databases"`
	Users     []MongoUser     `json:"users"`
	URI       string          `json:"uri"`
}

func mongoAccountDatabases(account string) ([]MongoDatabase, error) {
	out, err := mongoAdmin(`
const res = [];
for (const d of conn.getDB('admin').adminCommand({listDatabases: 1}).databases) {
  if (!d.name.startsWith(A.prefix)) continue;
  const st = conn.getDB(d.name).stats();
  res.push({name: d.name, size_mb: Math.round(Number(d.sizeOnDisk || 0) / 104857.6) / 10, collections: Number(st.collections || 0)});
}
print(JSON.stringify(res));
`, map[string]string{"prefix": account + "_"})
	if err != nil {
		return nil, err
	}
	var dbs []MongoDatabase
	err = json.Unmarshal([]byte(out), &dbs)
	return dbs, err
}

// MongoOverview lists the account's databases and users.
func (c *ClientService) MongoOverview(account string) (*MongoOverview, error) {
	ov := &MongoOverview{Databases: []MongoDatabase{}, Users: []MongoUser{}, URI: "mongodb://USER:PASSWORD@127.0.0.1:27017/DATABASE?authSource=admin"}
	if !MongoInstalled() {
		return ov, nil
	}
	ov.Installed = true
	dbs, err := mongoAccountDatabases(account)
	if err != nil {
		return nil, err
	}
	out, err := mongoAdmin(`
const res = [];
for (const u of conn.getDB('admin').getUsers({filter: {user: {$regex: '^' + A.prefix}}}).users || []) {
  res.push({name: u.user, roles: (u.roles || []).filter(r => r.db.startsWith(A.prefix)).map(r => ({user: u.user, role: r.role, db: r.db}))});
}
print(JSON.stringify(res));
`, map[string]string{"prefix": account + "_"})
	if err != nil {
		return nil, err
	}
	var users []struct {
		Name  string `json:"name"`
		Roles []struct {
			User string `json:"user"`
			Role string `json:"role"`
			DB   string `json:"db"`
		} `json:"roles"`
	}
	_ = json.Unmarshal([]byte(out), &users)
	byDB := map[string][]MGrant{}
	for _, u := range users {
		if !mongoOwns(account, u.Name) {
			continue
		}
		mu := MongoUser{Name: u.Name, Roles: []MRole{}}
		for _, r := range u.Roles {
			mu.Roles = append(mu.Roles, MRole{DB: r.DB, Role: r.Role})
			byDB[r.DB] = append(byDB[r.DB], MGrant{User: u.Name, Role: r.Role})
		}
		ov.Users = append(ov.Users, mu)
	}
	for i := range dbs {
		dbs[i].Users = byDB[dbs[i].Name]
		if dbs[i].Users == nil {
			dbs[i].Users = []MGrant{}
		}
	}
	ov.Databases = dbs
	return ov, nil
}

// CreateMongoDatabase creates <account>_<suffix> (MongoDB needs one collection to keep a
// database), optionally with a user that owns it.
func (c *ClientService) CreateMongoDatabase(account, suffix, userSuffix, password string) (string, error) {
	if err := requireMongo(); err != nil {
		return "", err
	}
	db, err := mongoName(account, suffix, "database")
	if err != nil {
		return "", err
	}
	if err := CheckCountLimit(account, "databases", accountDatabaseCount(account)); err != nil {
		return "", err
	}
	if _, err := mongoAdmin(`
const d = conn.getDB(A.db);
if (d.getCollectionNames().length) throw new Error('database ' + A.db + ' already exists');
d.createCollection('default');
print(JSON.stringify({ok: 1}));
`, map[string]string{"db": db}); err != nil {
		return "", err
	}
	if strings.TrimSpace(userSuffix) != "" {
		u, err := mongoName(account, userSuffix, "user")
		if err != nil {
			return db, err
		}
		exists, _ := mongoUserExists(u)
		if !exists {
			if err := c.createMongoUser(u, password); err != nil {
				return db, err
			}
		}
		if err := c.GrantMongo(account, u, db, "dbOwner"); err != nil {
			return db, err
		}
	}
	return db, nil
}

func mongoUserExists(user string) (bool, error) {
	out, err := mongoAdmin(`print(JSON.stringify({exists: !!conn.getDB('admin').getUser(A.user)}));`, map[string]string{"user": user})
	if err != nil {
		return false, err
	}
	return strings.Contains(out, "true"), nil
}

func (c *ClientService) createMongoUser(user, password string) error {
	if len(password) < 8 {
		return fmt.Errorf("the password needs at least 8 characters")
	}
	_, err := mongoAdmin(`conn.getDB('admin').createUser({user: A.user, pwd: A.password, roles: []}); print(JSON.stringify({ok: 1}));`,
		map[string]string{"user": user, "password": password})
	return err
}

// CreateMongoUser creates a user of the account with no access yet.
func (c *ClientService) CreateMongoUser(account, suffix, password string) (string, error) {
	if err := requireMongo(); err != nil {
		return "", err
	}
	u, err := mongoName(account, suffix, "user")
	if err != nil {
		return "", err
	}
	if exists, _ := mongoUserExists(u); exists {
		return "", fmt.Errorf("user %s already exists", u)
	}
	return u, c.createMongoUser(u, password)
}

// SetMongoPassword changes a user's password.
func (c *ClientService) SetMongoPassword(account, user, password string) error {
	if !mongoOwns(account, user) {
		return fmt.Errorf("%s is not a user of this account", user)
	}
	if len(password) < 8 {
		return fmt.Errorf("the password needs at least 8 characters")
	}
	_, err := mongoAdmin(`conn.getDB('admin').updateUser(A.user, {pwd: A.password}); print(JSON.stringify({ok: 1}));`,
		map[string]string{"user": user, "password": password})
	return err
}

// GrantMongo sets a user's role on a database (replacing any role it had there).
func (c *ClientService) GrantMongo(account, user, db, role string) error {
	if !mongoOwns(account, user) || !mongoOwns(account, db) {
		return fmt.Errorf("both the user and the database must belong to this account")
	}
	switch role {
	case "dbOwner", "readWrite", "read":
	default:
		return fmt.Errorf("role must be dbOwner, readWrite or read")
	}
	_, err := mongoAdmin(`
const admin = conn.getDB('admin');
const u = admin.getUser(A.user);
if (!u) throw new Error('user not found');
const old = (u.roles || []).filter(r => r.db === A.db);
if (old.length) admin.revokeRolesFromUser(A.user, old);
admin.grantRolesToUser(A.user, [{role: A.role, db: A.db}]);
print(JSON.stringify({ok: 1}));
`, map[string]string{"user": user, "db": db, "role": role})
	return err
}

// RevokeMongo removes every role a user has on a database.
func (c *ClientService) RevokeMongo(account, user, db string) error {
	if !mongoOwns(account, user) || !mongoOwns(account, db) {
		return fmt.Errorf("both the user and the database must belong to this account")
	}
	_, err := mongoAdmin(`
const admin = conn.getDB('admin');
const u = admin.getUser(A.user);
const old = u ? (u.roles || []).filter(r => r.db === A.db) : [];
if (old.length) admin.revokeRolesFromUser(A.user, old);
print(JSON.stringify({ok: 1}));
`, map[string]string{"user": user, "db": db})
	return err
}

// DeleteMongoDatabase drops a database and the users' roles on it.
func (c *ClientService) DeleteMongoDatabase(account, db string) error {
	if !mongoOwns(account, db) {
		return fmt.Errorf("%s is not a database of this account", db)
	}
	_, err := mongoAdmin(`
const admin = conn.getDB('admin');
for (const u of admin.getUsers({filter: {user: {$regex: '^' + A.prefix}}}).users || []) {
  const old = (u.roles || []).filter(r => r.db === A.db);
  if (old.length) admin.revokeRolesFromUser(u.user, old);
}
conn.getDB(A.db).dropDatabase();
print(JSON.stringify({ok: 1}));
`, map[string]string{"db": db, "prefix": account + "_"})
	return err
}

// DeleteMongoUser drops a user.
func (c *ClientService) DeleteMongoUser(account, user string) error {
	if !mongoOwns(account, user) {
		return fmt.Errorf("%s is not a user of this account", user)
	}
	_, err := mongoAdmin(`conn.getDB('admin').dropUser(A.user); print(JSON.stringify({ok: 1}));`, map[string]string{"user": user})
	return err
}

// ── Browser ──────────────────────────────────────────────────────────────────

// MongoCollection is one collection with its size.
type MongoCollection struct {
	Name    string `json:"name"`
	Count   int64  `json:"count"`
	Indexes []any  `json:"indexes"`
}

// MongoCollections lists the collections of an account database.
func (c *ClientService) MongoCollections(account, db string) ([]MongoCollection, error) {
	if !mongoOwns(account, db) {
		return nil, fmt.Errorf("%s is not a database of this account", db)
	}
	out, err := mongoAdmin(`
const d = conn.getDB(A.db);
const res = d.getCollectionNames().sort().map(n => ({name: n, count: Number(d.getCollection(n).estimatedDocumentCount()), indexes: d.getCollection(n).getIndexes().map(i => ({name: i.name, key: i.key, unique: !!i.unique}))}));
print(EJSON.stringify(res, {relaxed: true}));
`, map[string]string{"db": db})
	if err != nil {
		return nil, err
	}
	var list []MongoCollection
	err = json.Unmarshal([]byte(out), &list)
	return list, err
}

// MongoFindResult is one page of documents (Extended JSON, relaxed).
type MongoFindResult struct {
	Total int64             `json:"total"`
	Docs  []json.RawMessage `json:"docs"`
}

// MongoFind returns documents of a collection that match an Extended JSON filter.
func (c *ClientService) MongoFind(account, db, coll, filter, sort string, skip, limit int) (*MongoFindResult, error) {
	if !mongoOwns(account, db) || !mongoCollRe.MatchString(coll) || strings.HasPrefix(coll, "system.") {
		return nil, fmt.Errorf("invalid database or collection")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if skip < 0 {
		skip = 0
	}
	if strings.TrimSpace(filter) == "" {
		filter = "{}"
	}
	// The browser runs with the server's admin login: no server-side JavaScript.
	for _, op := range []string{"$where", "$function", "$accumulator"} {
		if strings.Contains(filter, op) || strings.Contains(sort, op) {
			return nil, fmt.Errorf("%s is not allowed in the browser", op)
		}
	}
	if strings.TrimSpace(sort) == "" {
		sort = `{"_id": -1}`
	}
	out, err := mongoAdmin(`
const col = conn.getDB(A.db).getCollection(A.coll);
const f = EJSON.parse(A.filter);
const s = EJSON.parse(A.sort);
const docs = col.find(f).sort(s).skip(A.skip).limit(A.limit).toArray();
print(EJSON.stringify({total: col.countDocuments(f), docs: docs}, {relaxed: true}));
`, map[string]any{"db": db, "coll": coll, "filter": filter, "sort": sort, "skip": skip, "limit": limit})
	if err != nil {
		return nil, fmt.Errorf("query failed: %s", strings.TrimPrefix(err.Error(), "Uncaught "))
	}
	var r MongoFindResult
	err = json.Unmarshal([]byte(out), &r)
	return &r, err
}

// MongoWrite inserts, replaces or deletes one document, or creates / drops a collection.
func (c *ClientService) MongoWrite(account, db, coll, op, id, doc string) error {
	if !mongoOwns(account, db) || !mongoCollRe.MatchString(coll) || strings.HasPrefix(coll, "system.") {
		return fmt.Errorf("invalid database or collection")
	}
	if len(doc) > 4<<20 {
		return fmt.Errorf("the document is too large")
	}
	script := map[string]string{
		"insert":     `const r = conn.getDB(A.db).getCollection(A.coll).insertOne(EJSON.parse(A.doc));`,
		"replace":    `const d = EJSON.parse(A.doc); delete d._id; const r = conn.getDB(A.db).getCollection(A.coll).replaceOne({_id: EJSON.parse(A.id)}, d); if (!r.matchedCount) throw new Error('document not found');`,
		"delete":     `const r = conn.getDB(A.db).getCollection(A.coll).deleteOne({_id: EJSON.parse(A.id)}); if (!r.deletedCount) throw new Error('document not found');`,
		"create":     `conn.getDB(A.db).createCollection(A.coll);`,
		"drop":       `conn.getDB(A.db).getCollection(A.coll).drop();`,
		"drop-index": `conn.getDB(A.db).getCollection(A.coll).dropIndex(A.id);`,
		"add-index":  `const spec = EJSON.parse(A.doc); conn.getDB(A.db).getCollection(A.coll).createIndex(spec.key, spec.options || {});`,
	}[op]
	if script == "" {
		return fmt.Errorf("unknown operation")
	}
	_, err := mongoAdmin(script+"\nprint(JSON.stringify({ok: 1}));", map[string]string{"db": db, "coll": coll, "id": id, "doc": doc})
	if err != nil {
		return fmt.Errorf("%s", strings.TrimPrefix(err.Error(), "Uncaught "))
	}
	return nil
}

// DropAccountMongo removes every database and user of an account (account deletion).
func DropAccountMongo(account string) {
	if !MongoInstalled() {
		return
	}
	c := GetClientService()
	if ov, err := c.MongoOverview(account); err == nil {
		for _, d := range ov.Databases {
			_ = c.DeleteMongoDatabase(account, d.Name)
		}
		for _, u := range ov.Users {
			_ = c.DeleteMongoUser(account, u.Name)
		}
	}
}
