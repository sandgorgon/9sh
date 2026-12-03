package main

import (
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	auth "github.com/sandgorgon/9auth"

	"github.com/sandgorgon/9sh/job"
	"github.com/sandgorgon/9sh/kyu/eval"
	"github.com/sandgorgon/9sh/remote"
)

// serveLogf is -serve's log: one timestamped line on stderr per event.
func serveLogf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s 9sh: %s\n", time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(format, args...))
}

// serve is -serve's whole run after bootstrap: say what's being served
// and how to get in, then wait for SIGINT/SIGTERM. Stdin is never read,
// so it runs the same under systemd, nohup or a terminal. SIGHUP is
// ignored, so closing the terminal that started it doesn't stop it.
//
// On shutdown it closes the listeners (removing a -listen-unix socket
// file) and kills the jobs still running: nothing could reach them once
// this 9sh is gone. The deferred cleanup in run (session history, the
// /env scratch directory) follows.
func serve(env *eval.Env, listeners []net.Listener, listenAddr, listenUnixPath string) int {
	env.SetPassthroughBlocked("9sh -serve has no terminal to hand a fullscreen program")
	signal.Ignore(syscall.SIGHUP)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(stop)

	serveLogf("serving (version %s, pid %d)", version, os.Getpid())
	if listenAddr != "" {
		serveLogf("listening on %s (mutual TLS)", listenAddr)
		if id, err := auth.Load(); err == nil {
			serveLogf("this host's fingerprint: %s", id.Fingerprint())
			serveLogf("  peers dial it with: bind dial(\"<this host>:<port>\", \"%s\"), /n/<name>", id.Fingerprint())
		}
		if path, err := remote.AuthorizedPeersPath(); err == nil {
			ap, err := auth.LoadAuthorizedPeers(path)
			switch {
			case err != nil:
				serveLogf("warning: reading %s: %v", path, err)
			case len(ap) == 0:
				serveLogf("warning: no peers are authorized, so nobody can connect: add a peer's `9sh -fingerprint` output and a permission (read, propose or write) to %s, then restart", path)
			default:
				serveLogf("%d authorized peer(s), from %s (read at startup)", len(ap), path)
			}
		}
	}
	if listenUnixPath != "" {
		serveLogf("listening on unix socket %s (this user only)", listenUnixPath)
	}

	sig := <-stop
	serveLogf("%v: shutting down", sig)
	for _, l := range listeners {
		l.Close()
	}
	if mgr := env.LocalJobManager(); mgr != nil {
		killRunning(mgr)
	}
	return 0
}

// killRunning kills every job that hasn't finished and reports how many.
func killRunning(mgr *job.Manager) {
	n := 0
	for _, j := range mgr.List() {
		switch j.Status().State {
		case job.StateRunning, job.StateStopped, job.StatePending:
			if j.Ctl("kill") == nil {
				n++
			}
		}
	}
	if n > 0 {
		serveLogf("killed %d running job(s)", n)
	}
}
