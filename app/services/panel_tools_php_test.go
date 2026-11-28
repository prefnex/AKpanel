package services

import (
	"os"
	"strings"
	"testing"
)

const rcBootstrapSample = `<?php
function array_keys_recursive($array)
{
    return [];
}

/**
 * Get first element from an array
 */
function array_first($array)
{
    if (is_array($array)) {
        reset($array);
        foreach ($array as $element) {
            return $element;
        }
    }
}

function asciiwords($str)
{
    return $str;
}
`

func TestGuardArrayFirst(t *testing.T) {
	out, changed := guardArrayFirst(rcBootstrapSample)
	if !changed {
		t.Fatal("expected a patch")
	}
	if !strings.Contains(out, "if (!function_exists('array_first')) {\n    function array_first($array)\n    {\n") {
		t.Fatalf("guard missing:\n%s", out)
	}
	if !strings.Contains(out, "function asciiwords($str)\n{") || !strings.Contains(out, "function array_keys_recursive") {
		t.Fatal("neighbouring functions damaged")
	}
	if strings.Count(out, "{") != strings.Count(out, "}") {
		t.Fatalf("unbalanced braces:\n%s", out)
	}
	again, changed2 := guardArrayFirst(out)
	if changed2 || again != out {
		t.Fatal("patch is not idempotent")
	}
	if _, ch := guardArrayFirst("<?php\nfunction other() {}\n"); ch {
		t.Fatal("patched a file without array_first")
	}
}

func TestPhpFatal(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   bool
	}{
		{500, "", true},
		{200, "<b>Fatal error</b>: Cannot redeclare function array_first()", true},
		{500, strings.Repeat("x", 200) + " DATABASE ERROR: CONNECTION FAILED!", false},
		{200, "<html>login</html>", false},
		{302, "", false},
	}
	for _, c := range cases {
		if got := phpFatal(c.status, []byte(c.body)); got != c.want {
			t.Errorf("phpFatal(%d, %q) = %v, want %v", c.status, c.body, got, c.want)
		}
	}
}

func TestMergeUserINI(t *testing.T) {
	managed := map[string]string{"memory_limit": "256M", "max_execution_time": "300"}
	in := "; my notes\ndisplay_errors = On\nmemory_limit=64M\nmemory_limit = 32M\n"
	out := mergeUserINI(in, managed)
	want := "; my notes\ndisplay_errors = On\nmemory_limit = 256M\nmax_execution_time = 300\n"
	if out != want {
		t.Fatalf("got %q want %q", out, want)
	}
	if got := mergeUserINI("", managed); got != "max_execution_time = 300\nmemory_limit = 256M\n" {
		t.Fatalf("empty merge: %q", got)
	}
}

// TestGuardArrayFirstFile patches a real bootstrap.php (AKPANEL_RC_BOOTSTRAP) and writes
// <file>.patched next to it; used by the Roundcube-on-PHP-8.5 container check.
func TestGuardArrayFirstFile(t *testing.T) {
	src := os.Getenv("AKPANEL_RC_BOOTSTRAP")
	if src == "" {
		t.Skip("set AKPANEL_RC_BOOTSTRAP")
	}
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	out, changed := guardArrayFirst(string(b))
	if !changed {
		t.Fatal("real bootstrap.php was not patched")
	}
	if err := os.WriteFile(src+".patched", []byte(out), 0644); err != nil {
		t.Fatal(err)
	}
}
