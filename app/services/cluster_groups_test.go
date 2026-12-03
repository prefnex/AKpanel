package services

import (
	"strings"
	"testing"
)

func TestValidateHAGroup(t *testing.T) {
	all := []string{"web", "database", "storage"}
	servers := map[string]ClusterNode{
		"a": {ID: "a", Name: "A", Roles: all}, "b": {ID: "b", Name: "B", Roles: all},
		"c": {ID: "c", Name: "C", Roles: all}, "d": {ID: "d", Name: "D", Roles: []string{"database"}},
	}
	base := func() HAGroupRequest {
		return HAGroupRequest{Name: "EU", Members: []string{"a", "b"}, DataServer: "a",
			Storage:  HAStorage{Type: "glusterfs"},
			Database: HADatabase{Mode: "replica", Members: []string{"b"}}}
	}
	r := base()
	if err := validateHAGroup(&r, servers); err != nil {
		t.Fatal(err)
	}
	if r.Database.Members[0] != "a" {
		t.Fatalf("data server not added as the replica primary: %v", r.Database.Members)
	}
	cases := map[string]func(*HAGroupRequest){
		"two web servers":           func(r *HAGroupRequest) { r.Members = []string{"a"} },
		"web role":                  func(r *HAGroupRequest) { r.Members = []string{"a", "d"} },
		"Galera is not available":   func(r *HAGroupRequest) { r.Database = HADatabase{Mode: "galera", Members: []string{"a", "b", "d"}} },
		"bucket as a URL":           func(r *HAGroupRequest) { r.Storage = HAStorage{Type: "juicefs", Endpoint: "my-bucket"} },
		"storage must be":           func(r *HAGroupRequest) { r.Storage = HAStorage{Type: "ceph"} },
		"choose the storage server": func(r *HAGroupRequest) { r.Storage = HAStorage{Type: "nfs"} },
		"choose the group's":        func(r *HAGroupRequest) { r.DataServer = "zz" },
		"at least one replica":      func(r *HAGroupRequest) { r.Database = HADatabase{Mode: "replica"} },
	}
	for want, mod := range cases {
		r := base()
		mod(&r)
		if err := validateHAGroup(&r, servers); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: got %v", want, err)
		}
	}
	r = base()
	r.Storage, r.Database = HAStorage{Type: "nfs", Server: "c"}, HADatabase{Mode: "single", Members: []string{"b", "c"}}
	if err := validateHAGroup(&r, servers); err != nil || len(r.Database.Members) != 1 || r.Database.Members[0] != "a" || r.Entry.Mode != "roundrobin" {
		t.Fatalf("nfs + single: %v %+v %+v", err, r.Database, r.Entry)
	}
	r = base()
	r.Storage = HAStorage{Type: "juicefs", Endpoint: "https://s3.example.com/bucket/"}
	if err := validateHAGroup(&r, servers); err != nil || r.Storage.Endpoint != "https://s3.example.com/bucket" || r.Storage.CacheGB != 10 {
		t.Fatalf("%v %+v", err, r.Storage)
	}
}
