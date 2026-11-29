package services

import (
	"reflect"
	"testing"
)

func TestUpstreamOf(t *testing.T) {
	for in, want := range map[string]string{
		"8.3.37-3+debsuryorg26.04.1+1": "8.3.37",
		"1:8.2.10-1":                   "8.2.10",
		"8.4.1~rc1":                    "8.4.1",
		"":                             "",
	} {
		if got := upstreamOf(in); got != want {
			t.Errorf("upstreamOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBranchAndSort(t *testing.T) {
	if branchOf("8.3.13") != "8.3" || branchOf("8.3") != "" || branchOf("x") != "" {
		t.Fatal("branchOf")
	}
	vs := []string{"8.3.9", "8.3.13", "8.3.2", "8.10.1"}
	sortFullVersions(vs)
	if want := []string{"8.10.1", "8.3.13", "8.3.9", "8.3.2"}; !reflect.DeepEqual(vs, want) {
		t.Fatalf("sorted %v", vs)
	}
}

func TestFailedModules(t *testing.T) {
	out := `PHP Warning:  PHP Startup: Unable to load dynamic library 'sockets.so' (tried: ...) in Unknown on line 0
PHP Warning:  PHP Startup: Unable to load dynamic library 'redis' (tried: ...)
PHP Warning:  PHP Startup: Unable to load dynamic library 'sockets.so' (again)`
	if got := failedModules(out); !reflect.DeepEqual(got, []string{"sockets", "redis"}) {
		t.Fatalf("failedModules = %v", got)
	}
	if !startupProblem(out) || startupProblem("8.3.13") {
		t.Fatal("startupProblem")
	}
}

func TestIniExtRe(t *testing.T) {
	ini := "; comment\nextension=mysqli.so\n zend_extension = opcache\nextension=\"redis.so\"\n;extension=gd\n"
	var got []string
	for _, m := range iniExtRe.FindAllStringSubmatch(ini, -1) {
		got = append(got, m[1])
	}
	if want := []string{"mysqli", "opcache", "redis"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}
