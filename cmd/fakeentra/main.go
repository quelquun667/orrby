//go:build entratest

// Command fakeentra is a fake Microsoft Entra ID for the trial of the real
// Orrby binary without a tenant: a fake Microsoft Graph and a fake sign-in
// in one TLS server. It is built only with the tag entratest and is never
// part of a published build.
//
// It prints its address (https://127.0.0.1:<port>) on the first line of its
// output, writes its certificate to -ca, and reads commands on its input
// (and on /_ctl/<command>?a=<arg> from this machine): status, disable <p>,
// enable <p>, delete <p>, leave <p> <group>, join <p> <group>,
// rename <group> <name>, throttle <n>, unavailable <n>, expire, unexpire,
// forbid <path prefix>, unforbid, newapp <client id> <secret>,
// allowdisabled on|off, visibility <group> <value>, unified <group> on|off,
// security <group> on|off, dropgroup <group>, tokenfault <name>.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "fakeentra:", err)
		os.Exit(1)
	}
}

func run(args []string, in io.Reader, out, errOut io.Writer) error {
	cfg := DefaultConfig()
	fs := flag.NewFlagSet("fakeentra", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&cfg.Addr, "listen", cfg.Addr, "listen address, loopback only")
	ca := fs.String("ca", "fakeentra-ca.pem", "file the certificate is written to")
	fs.StringVar(&cfg.Tenant, "tenant", cfg.Tenant, "tenant id")
	fs.StringVar(&cfg.GraphClient, "graph-client", cfg.GraphClient, "application id that reads Graph")
	fs.StringVar(&cfg.GraphSecret, "graph-secret", cfg.GraphSecret, "its client secret")
	fs.StringVar(&cfg.SSOClient, "sso-client", cfg.SSOClient, "application id of the sign-in")
	fs.StringVar(&cfg.SSOSecret, "sso-secret", cfg.SSOSecret, "its client secret")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !strings.HasPrefix(cfg.Addr, "127.0.0.1:") && !strings.HasPrefix(cfg.Addr, "localhost:") {
		return fmt.Errorf("-listen must be on the loopback, got %q", cfg.Addr)
	}
	f, err := NewFake(cfg)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := os.WriteFile(*ca, f.CAPEM(), 0o600); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(out, f.URL())
	_, _ = fmt.Fprintf(out, "tenant %s\ngraph app %s\nsign-in app %s\n", cfg.Tenant, cfg.GraphClient, cfg.SSOClient)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	lines := make(chan string)
	go func() {
		sc := bufio.NewScanner(in)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	for {
		select {
		case <-stop:
			return nil
		case line := <-lines:
			words := strings.Fields(line)
			if len(words) == 0 {
				continue
			}
			if words[0] == "quit" {
				return nil
			}
			res, err := f.Ctl(words)
			if err != nil {
				_, _ = fmt.Fprintln(out, "error:", err)
				continue
			}
			_, _ = fmt.Fprintln(out, strings.TrimRight(res, "\n"))
		}
	}
}
