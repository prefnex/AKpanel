// akpanel-sendmail is PHP's sendmail_path on AKpanel servers. It hands the message to the
// panel over /run/akpanel/sendmail.sock; the panel identifies the account from the socket's
// peer credentials, applies its sending limits and spam scan, and queues the message.
// It is a separate, dependency-free program because it runs as the hosting account.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"
)

const (
	sock    = "/run/akpanel/sendmail.sock"
	maxSize = 30 << 20
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	c, err := net.DialTimeout("unix", sock, 5*time.Second)
	if err != nil {
		fmt.Fprintln(os.Stderr, "akpanel-sendmail: the panel's mail service is not running")
		return 75 // EX_TEMPFAIL
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Minute))
	b, _ := json.Marshal(struct {
		Args []string `json:"args"`
	}{args})
	if _, err := c.Write(append(b, '\n')); err != nil {
		return 75
	}
	if _, err := io.Copy(c, io.LimitReader(os.Stdin, maxSize+1)); err != nil {
		return 75
	}
	_ = c.(*net.UnixConn).CloseWrite()
	line, _ := bufio.NewReader(c).ReadString('\n')
	code, text, _ := strings.Cut(strings.TrimSpace(line), " ")
	n := 75
	if _, err := fmt.Sscanf(code, "%d", &n); err != nil {
		n = 75
	}
	if n != 0 {
		fmt.Fprintln(os.Stderr, "akpanel-sendmail: "+text)
	}
	return n
}
