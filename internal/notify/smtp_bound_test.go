package notify

import (
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

// A mail server that never ends its reply is hung up on after maxSMTPReplies,
// whether it speaks at the greeting, on one line or many, or later on.
func TestAnEndlessSMTPReplyIsCutShort(t *testing.T) {
	line := strings.Repeat("a", 1024)
	for name, script := range map[string]func(w io.Writer) error{
		"one line": func(w io.Writer) error { _, err := io.WriteString(w, line); return err },
		"many lines": func(w io.Writer) error {
			_, err := io.WriteString(w, "220-"+line+"\r\n")
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			sent := make(chan int, 1)
			go func() {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				defer c.Close()
				_, _ = io.WriteString(c, "220-")
				n := 0
				for n < 64<<20 && script(c) == nil {
					n += len(line)
				}
				sent <- n
			}()
			host, port, _ := net.SplitHostPort(ln.Addr().String())
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err = SendMail(ctx, map[string]string{"host": host, "port": port, "from": "a@example.com", "tls": "none"}, []string{"b@example.com"}, "s", "b")
			if err == nil || !strings.Contains(err.Error(), "replies are longer") {
				t.Errorf("err = %.200v, want the length of the replies", err)
			} else if retryable(err) {
				t.Error("the delivery would be tried again")
			}
			// The rest is what the sockets hold in between.
			if n := <-sent; n >= 64<<20 {
				t.Errorf("the server could send %d bytes", n)
			}
		})
	}
}
