package remote

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	p9 "github.com/sandgorgon/9p"
	"github.com/sandgorgon/9p/client"
	"github.com/sandgorgon/9p/examples/dirfs"
	"github.com/sandgorgon/9p/ns"
	"github.com/sandgorgon/9p/server"
	"github.com/sandgorgon/9sh/nsfs"
)

// TestErrnoPassesThroughNamespace: a server dialed over a unix socket
// and bound into the namespace, which is served on to a 9P2000.u
// client, as 9vcs reaches 9ramfs through 9sh. The backend's errno must
// reach that client (9vcs tells lock contention from a broken
// connection by EEXIST), and listings must decode for readers of both
// versions.
func TestErrnoPassesThroughNamespace(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	backend, err := dirfs.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(t.TempDir(), "b.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go (&server.Server{FS: backend}).Serve(l)

	ctx := context.Background()
	conn, err := Dial(ctx, sock)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	namespace := nsfs.New()
	if err := namespace.BindFS(conn.FS(), "", "/n/ram", ns.Replace); err != nil {
		t.Fatal(err)
	}

	for _, unix := range []bool{true, false} {
		cc, sc := net.Pipe()
		go func() {
			defer sc.Close()
			(&server.Server{FS: namespace}).ServeConn(sc)
		}()
		var opts []client.Option
		if unix {
			opts = append(opts, client.WithUnixExtensions())
		}
		c, err := client.NewClient(cc, opts...)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, err := c.Attach("9vcs", ""); err != nil {
			t.Fatal(err)
		}

		_, err = c.Create("/n/ram/lock", 0o644, p9.OWRITE)
		if err == nil {
			t.Fatal("creating an existing file succeeded")
		}
		if got := errors.Is(err, fs.ErrExist); got != unix {
			t.Errorf(".u=%v: create of an existing file: %v; matches EEXIST: %v", unix, err, got)
		}
		// A walk that stops short is reported by the client itself, so
		// it matches ENOENT on either version.
		if _, err := c.Open("/n/ram/missing", p9.OREAD); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf(".u=%v: open of a missing file: %v; want ENOENT", unix, err)
		}

		f, err := c.Open("/n/ram", p9.OREAD)
		if err != nil {
			t.Fatal(err)
		}
		entries, err := f.ReadDir()
		f.Close()
		var names []string
		for _, e := range entries {
			names = append(names, e.Name)
		}
		if err != nil || !slices.Equal(names, []string{"lock"}) {
			t.Errorf(".u=%v: listing = %v, %v; want [lock]", unix, names, err)
		}
	}
}
