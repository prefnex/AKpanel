package services

import (
	"context"
	"crypto/subtle"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Accounts imported from another panel keep the password their owner knows: the panel stores
// the Linux hash (crypt(3), "$6$…", "$y$…") until the first sign-in, when it becomes bcrypt.

var cryptHashRe = regexp.MustCompile(`^\$(1|5|6|y|gy|7)\$[A-Za-z0-9./$=,]{8,250}$`)

// IsCryptHash reports whether h is a crypt(3) hash other than bcrypt.
func IsCryptHash(h string) bool { return cryptHashRe.MatchString(h) }

// VerifyCryptHash checks a password against a crypt(3) hash with the system's own libcrypt
// (perl-base is part of every Debian/Ubuntu install). Both values go through stdin, so
// neither shows up in the process list.
func VerifyCryptHash(hash, password string) bool {
	if !IsCryptHash(hash) || password == "" || len(password) > 512 || strings.ContainsAny(password, "\n\r\x00") {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "perl", "-e", `chomp(my $h=<STDIN>); chomp(my $p=<STDIN>); my $r=crypt($p,$h); print defined $r ? $r : "";`)
	cmd.Stdin = strings.NewReader(hash + "\n" + password + "\n")
	out, err := cmd.Output()
	return err == nil && len(out) > 0 && subtle.ConstantTimeCompare(out, []byte(hash)) == 1
}
