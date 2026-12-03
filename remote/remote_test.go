package remote

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	auth "github.com/sandgorgon/9auth"
	p9 "github.com/sandgorgon/9p"
	"github.com/sandgorgon/9p/examples/dirfs"
	"github.com/sandgorgon/9p/examples/memfs"
	"github.com/sandgorgon/9p/server"

	"github.com/sandgorgon/9p/ns"
	"github.com/sandgorgon/9sh/nsfs"
)

// loadIdentity generates (and persists) a fresh 9auth identity under its
// own isolated config dir — auth.Load resolves its path from process-wide
// env, which can't safely vary per goroutine, so every identity a test
// needs is loaded sequentially, before any concurrent dial/listen starts.
func loadIdentity(t *testing.T, tag string) *auth.Identity {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, tag))
	id, err := auth.Load()
	if err != nil {
		t.Fatalf("loading %s identity: %v", tag, err)
	}
	return id
}

func TestDialListenEndToEnd(t *testing.T) {
	serverID := loadIdentity(t, "server")
	clientID := loadIdentity(t, "client")

	fs := memfs.New()
	if err := writeMemFile(fs, "greeting", []byte("hello from server\n")); err != nil {
		t.Fatalf("seeding memfs: %v", err)
	}

	authorized := auth.AuthorizedPeers{clientID.Fingerprint(): auth.PermWrite}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := listen(ctx, serverID, authorized, nil, "127.0.0.1:0", fs)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()

	knownPeers := auth.KnownPeers{} // empty: forces the first-connect TOFU prompt path
	prompt := strings.NewReader("yes\n")
	knownPeersPath := filepath.Join(t.TempDir(), "known-peers")

	conn, err := dialTCP(ctx, clientID, knownPeersPath, knownPeers, addr, prompt)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	if conn.Fingerprint() != serverID.Fingerprint() {
		t.Fatalf("fingerprint mismatch: got %s, want %s", conn.Fingerprint(), serverID.Fingerprint())
	}

	// The prompt-accept path should have persisted the pin to disk.
	saved, err := auth.LoadKnownPeers(knownPeersPath)
	if err != nil {
		t.Fatalf("LoadKnownPeers: %v", err)
	}
	if saved[addr] != serverID.Fingerprint() {
		t.Fatalf("known-peers not persisted after TOFU accept: got %v", saved)
	}

	root, err := conn.FS().Attach(ctx, "9sh", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	f, err := root.Walk(ctx, "greeting")
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if err := f.Open(ctx, p9.OREAD); err != nil {
		t.Fatalf("open: %v", err)
	}
	got, err := readAll(ctx, f)
	f.Close()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "hello from server\n" {
		t.Fatalf("got %q", got)
	}

	// Round-trip a write through the remote-FS adapter's Create/Write path.
	root2, err := conn.FS().Attach(ctx, "9sh", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	created, err := root2.Create(ctx, "new-file", 0644, p9.OWRITE)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := created.Write(ctx, 0, []byte("written remotely")); err != nil {
		t.Fatalf("write: %v", err)
	}
	created.Close()

	verify, err := readMemFile(fs, "new-file")
	if err != nil {
		t.Fatalf("verifying write landed server-side: %v", err)
	}
	if string(verify) != "written remotely" {
		t.Fatalf("server-side content = %q", verify)
	}
}

func TestListenRejectsUnauthorizedPeer(t *testing.T) {
	serverID := loadIdentity(t, "server")
	clientID := loadIdentity(t, "client")

	fs := memfs.New()

	// clientID's fingerprint is deliberately absent from authorized.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := listen(ctx, serverID, auth.AuthorizedPeers{}, nil, "127.0.0.1:0", fs)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()

	knownPeersPath := filepath.Join(t.TempDir(), "known-peers")
	_, err = dialTCP(ctx, clientID, knownPeersPath, auth.KnownPeers{}, addr, strings.NewReader("yes\n"))
	if err == nil {
		t.Fatal("expected dial to an unauthorized-peer listener to fail")
	}
}

func TestDialRefusesChangedFingerprint(t *testing.T) {
	serverID := loadIdentity(t, "server")
	clientID := loadIdentity(t, "client")

	fs := memfs.New()
	authorized := auth.AuthorizedPeers{clientID.Fingerprint(): auth.PermRead}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := listen(ctx, serverID, authorized, nil, "127.0.0.1:0", fs)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()

	// known-peers already pins addr to a fingerprint that isn't serverID's
	// real one — simulating a changed/impersonated peer.
	known := auth.KnownPeers{addr: "0000000000000000000000000000000000000000000000000000000000000000"}
	knownPeersPath := filepath.Join(t.TempDir(), "known-peers")
	_, err = dialTCP(ctx, clientID, knownPeersPath, known, addr, strings.NewReader("yes\n"))
	if err == nil {
		t.Fatal("expected dial to refuse a changed fingerprint")
	}
	if !strings.Contains(err.Error(), "FINGERPRINT HAS CHANGED") {
		t.Fatalf("expected a fingerprint-changed error, got: %v", err)
	}
}

func TestAuthFSDeniesWriteWithoutPermission(t *testing.T) {
	serverID := loadIdentity(t, "server")
	clientID := loadIdentity(t, "client")

	fs := memfs.New()
	// Read-only permission: attach succeeds, but any mutation must fail.
	authorized := auth.AuthorizedPeers{clientID.Fingerprint(): auth.PermRead}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := listen(ctx, serverID, authorized, nil, "127.0.0.1:0", fs)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()

	knownPeersPath := filepath.Join(t.TempDir(), "known-peers")
	conn, err := dialTCP(ctx, clientID, knownPeersPath, auth.KnownPeers{}, addr, strings.NewReader("yes\n"))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	root, err := conn.FS().Attach(ctx, "9sh", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if _, err := root.Create(ctx, "nope", 0644, p9.OWRITE); err == nil {
		t.Fatal("expected Create to be denied for a read-only peer")
	}
}

// TestAuthFSProposePermitsWriteButNotDestructive checks the concrete
// Propose-vs-Write mapping authFile's doc comment settles: PermPropose is
// enough for Write/Create, but Remove and WStat still need PermWrite.
func TestAuthFSProposePermitsWriteButNotDestructive(t *testing.T) {
	serverID := loadIdentity(t, "server")
	clientID := loadIdentity(t, "client")

	fs := memfs.New()
	if err := writeMemFile(fs, "existing", []byte("content")); err != nil {
		t.Fatalf("seeding memfs: %v", err)
	}
	authorized := auth.AuthorizedPeers{clientID.Fingerprint(): auth.PermPropose}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := listen(ctx, serverID, authorized, nil, "127.0.0.1:0", fs)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()

	knownPeersPath := filepath.Join(t.TempDir(), "known-peers")
	conn, err := dialTCP(ctx, clientID, knownPeersPath, auth.KnownPeers{}, addr, strings.NewReader("yes\n"))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	root, err := conn.FS().Attach(ctx, "9sh", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	created, err := root.Create(ctx, "new-file", 0644, p9.OWRITE)
	if err != nil {
		t.Fatalf("expected Create to be permitted for a propose-level peer: %v", err)
	}
	if _, err := created.Write(ctx, 0, []byte("hi")); err != nil {
		t.Fatalf("expected Write to be permitted for a propose-level peer: %v", err)
	}
	created.Close()

	root2, err := conn.FS().Attach(ctx, "9sh", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	existing, err := root2.Walk(ctx, "existing")
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if err := existing.Remove(ctx); err == nil {
		t.Fatal("expected Remove to be denied for a propose-level peer")
	}
}

// TestListenWithRootPermsScopesPerRoot checks that a root-specific ACL
// governs its whole subtree (a peer with global read-only access can get
// elevated permission throughout one particular exported root, nested
// content included) without spilling over to a different, non-overridden
// root — even one containing a same-named subdirectory, which only ever
// matters if the override check ran again at that depth.
func TestListenWithRootPermsScopesPerRoot(t *testing.T) {
	// Unlike the other tests in this file, ListenWithRootPerms is the
	// real exported entry point (not the explicit-id/authorized `listen`
	// test helper), so it resolves its own identity and global
	// authorized-peers file from env-derived paths (auth.Load/
	// AuthorizedPeersPath) exactly as a real caller would — XDG_CONFIG_HOME
	// has to be pointed at the server's own config dir for that call
	// specifically, the same constraint loadIdentity's own doc comment
	// flags for auth.Load in general.
	serverDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", serverDir)
	serverID, err := auth.Load()
	if err != nil {
		t.Fatalf("server identity: %v", err)
	}

	clientDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", clientDir)
	clientID, err := auth.Load()
	if err != nil {
		t.Fatalf("client identity: %v", err)
	}

	fs := memfs.New()
	// /plain/elevated: a same-named subdirectory nested inside a
	// *different*, non-overridden root — proves the override check only
	// ever fires exactly at the top level, not by name match at any
	// depth. /elevated/nested: proves an override, once it does apply,
	// correctly governs everything beneath that root, not just the
	// top-level directory entry itself.
	root, err := fs.Attach(context.Background(), "test", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	plainDir, err := root.Create(context.Background(), "plain", p9.DMDIR|0755, p9.ORDWR)
	if err != nil {
		t.Fatalf("creating plain dir: %v", err)
	}
	if _, err := plainDir.Create(context.Background(), "elevated", p9.DMDIR|0755, p9.ORDWR); err != nil {
		t.Fatalf("creating plain/elevated dir: %v", err)
	}
	elevatedDir, err := root.Create(context.Background(), "elevated", p9.DMDIR|0755, p9.ORDWR)
	if err != nil {
		t.Fatalf("creating elevated dir: %v", err)
	}
	if _, err := elevatedDir.Create(context.Background(), "nested", p9.DMDIR|0755, p9.ORDWR); err != nil {
		t.Fatalf("creating elevated/nested dir: %v", err)
	}

	// Global ACL: read-only. Root override for "elevated": write.
	t.Setenv("XDG_CONFIG_HOME", serverDir)
	globalPath, err := AuthorizedPeersPath()
	if err != nil {
		t.Fatalf("AuthorizedPeersPath: %v", err)
	}
	if err := os.WriteFile(globalPath, []byte(clientID.Fingerprint()+" read\n"), 0o600); err != nil {
		t.Fatalf("writing global authorized-peers: %v", err)
	}
	rootPath := filepath.Join(t.TempDir(), "elevated-authorized-peers")
	if err := os.WriteFile(rootPath, []byte(clientID.Fingerprint()+" write\n"), 0o600); err != nil {
		t.Fatalf("writing root authorized-peers: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := ListenWithRootPerms(ctx, "127.0.0.1:0", fs, map[string]string{"elevated": rootPath})
	if err != nil {
		t.Fatalf("ListenWithRootPerms: %v", err)
	}
	addr := l.Addr().String()

	knownPeersPath := filepath.Join(t.TempDir(), "known-peers")
	conn, err := dialTCP(ctx, clientID, knownPeersPath, auth.KnownPeers{}, addr, strings.NewReader("yes\n"))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if conn.Fingerprint() != serverID.Fingerprint() {
		t.Fatalf("fingerprint mismatch: got %s, want %s", conn.Fingerprint(), serverID.Fingerprint())
	}

	attach := func() server.File {
		t.Helper()
		f, err := conn.FS().Attach(ctx, "9sh", "")
		if err != nil {
			t.Fatalf("attach: %v", err)
		}
		return f
	}

	// The plain root has no override: global read-only applies, so a
	// write must fail.
	plain, err := attach().Walk(ctx, "plain")
	if err != nil {
		t.Fatalf("walk plain: %v", err)
	}
	if _, err := plain.Create(ctx, "nope", 0644, p9.OWRITE); err == nil {
		t.Fatal("expected Create under the un-overridden root to be denied (global read-only)")
	}

	// A same-named "elevated" subdirectory nested inside "plain" must
	// not spuriously pick up the override just by matching its name —
	// only exactly-first-segment walks from the attach root ever
	// consult rootPerms at all.
	plainElevated, err := plain.Walk(ctx, "elevated")
	if err != nil {
		t.Fatalf("walk plain/elevated: %v", err)
	}
	if _, err := plainElevated.Create(ctx, "nope", 0644, p9.OWRITE); err == nil {
		t.Fatal("expected Create under plain/elevated to be denied (nested, not the overridden root itself)")
	}

	// The overridden root grants write, at the root itself...
	elevatedRoot, err := attach().Walk(ctx, "elevated")
	if err != nil {
		t.Fatalf("walk elevated: %v", err)
	}
	if _, err := elevatedRoot.Create(ctx, "ok", 0644, p9.OWRITE); err != nil {
		t.Fatalf("expected Create under the overridden root to be permitted: %v", err)
	}

	// ...and that grant correctly propagates to content nested beneath
	// it — a root override scopes the whole subtree, not just the one
	// top-level directory entry.
	nested, err := attach().Walk(ctx, "elevated")
	if err != nil {
		t.Fatalf("walk elevated (2nd): %v", err)
	}
	nested, err = nested.Walk(ctx, "nested")
	if err != nil {
		t.Fatalf("walk elevated/nested: %v", err)
	}
	if _, err := nested.Create(ctx, "ok", 0644, p9.OWRITE); err != nil {
		t.Fatalf("expected Create under elevated/nested to be permitted (inherits the root override): %v", err)
	}
}

// TestDialUnixEndToEnd exercises the whole path issue #9sh#2 asked for:
// a plain, unauthenticated 9P server on a Unix socket (exactly what a
// program like 9ed serves) reached through Dial with no TLS handshake and
// no 9auth identity involved at all — the socket's own permissions are
// the only trust boundary, same category as dirfs's local-directory bind.
func TestDialUnixEndToEnd(t *testing.T) {
	fs := memfs.New()
	if err := writeMemFile(fs, "greeting", []byte("hello from unix socket\n")); err != nil {
		t.Fatalf("seeding memfs: %v", err)
	}

	sockPath := filepath.Join(t.TempDir(), "9p.sock")
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()
	srv := &server.Server{FS: fs}
	go srv.Serve(l)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	conn, err := Dial(ctx, sockPath)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	if fp := conn.Fingerprint(); fp != "" {
		t.Fatalf("expected no fingerprint for an unauthenticated unix-socket dial, got %q", fp)
	}

	root, err := conn.FS().Attach(ctx, "9sh", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	f, err := root.Walk(ctx, "greeting")
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if err := f.Open(ctx, p9.OREAD); err != nil {
		t.Fatalf("open: %v", err)
	}
	got, err := readAll(ctx, f)
	f.Close()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "hello from unix socket\n" {
		t.Fatalf("got %q", got)
	}
}

// TestDialUnixSchemePrefix checks the "unix:"-prefixed form works
// identically to a bare absolute path — both should reach dialUnix, never
// dialTCP (which would otherwise try to resolve "unix:/..." as a
// host:port and fail confusingly).
func TestDialUnixSchemePrefix(t *testing.T) {
	fs := memfs.New()
	sockPath := filepath.Join(t.TempDir(), "9p.sock")
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()
	srv := &server.Server{FS: fs}
	go srv.Serve(l)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	conn, err := Dial(ctx, "unix:"+sockPath)
	if err != nil {
		t.Fatalf("Dial with unix: prefix: %v", err)
	}
	conn.Close()
}

// TestCheckUnixSocketPathLenRejectsOverlongPath checks the actionable
// error added after a deeply-nested scratchpad path produced a bare
// "connect: invalid argument" during #3's hands-on verification, with no
// indication the real cause was sockaddr_un.sun_path's 108-byte limit.
func TestCheckUnixSocketPathLenRejectsOverlongPath(t *testing.T) {
	ok := strings.Repeat("a", maxUnixSocketPathLen)
	if err := checkUnixSocketPathLen(ok); err != nil {
		t.Fatalf("path at the limit (%d bytes) should be accepted: %v", len(ok), err)
	}

	tooLong := ok + "a"
	err := checkUnixSocketPathLen(tooLong)
	if err == nil {
		t.Fatalf("expected a path one byte over the limit (%d bytes) to be rejected", len(tooLong))
	}
	if !strings.Contains(err.Error(), "108") && !strings.Contains(err.Error(), "sockaddr_un") {
		t.Fatalf("expected the error to explain the sockaddr_un limit, got: %v", err)
	}

	if _, err := dialUnix(context.Background(), tooLong); err == nil {
		t.Fatal("expected dialUnix to reject an overlong path before ever touching the syscall layer")
	}
	if _, err := ListenUnix(context.Background(), tooLong, memfs.New()); err == nil {
		t.Fatal("expected ListenUnix to reject an overlong path before ever touching the syscall layer")
	}
}

func TestUnixSocketPath(t *testing.T) {
	cases := []struct {
		addr     string
		wantPath string
		wantOK   bool
	}{
		{"127.0.0.1:1234", "", false},
		{"host.example.com:9999", "", false},
		{"/run/user/1000/9ed/12345.sock", "/run/user/1000/9ed/12345.sock", true},
		{"unix:/run/user/1000/9ed/12345.sock", "/run/user/1000/9ed/12345.sock", true},
	}
	for _, c := range cases {
		path, ok := unixSocketPath(c.addr)
		if ok != c.wantOK || path != c.wantPath {
			t.Errorf("unixSocketPath(%q) = (%q, %v), want (%q, %v)", c.addr, path, ok, c.wantPath, c.wantOK)
		}
	}
}

// TestListenUnixEndToEnd exercises #3's server side: fs served over
// ListenUnix, reached back through Dial (which already covers the client
// half in TestDialUnixEndToEnd) — no TLS, no 9auth, socket permissions
// plus a same-UID SO_PEERCRED check as the only gate.
func TestListenUnixEndToEnd(t *testing.T) {
	fs := memfs.New()
	if err := writeMemFile(fs, "greeting", []byte("hello from ListenUnix\n")); err != nil {
		t.Fatalf("seeding memfs: %v", err)
	}

	sockPath := filepath.Join(t.TempDir(), "9sh.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	l, err := ListenUnix(ctx, sockPath, fs)
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	defer l.Close()

	if st, err := os.Stat(sockPath); err != nil {
		t.Fatalf("stat socket: %v", err)
	} else if perm := st.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket permissions = %o, want 0600", perm)
	}

	conn, err := Dial(ctx, sockPath)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	root, err := conn.FS().Attach(ctx, "9sh", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	f, err := root.Walk(ctx, "greeting")
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if err := f.Open(ctx, p9.OREAD); err != nil {
		t.Fatalf("open: %v", err)
	}
	got, err := readAll(ctx, f)
	f.Close()
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "hello from ListenUnix\n" {
		t.Fatalf("got %q", got)
	}
}

// TestPeerUIDMatchesSelf sanity-checks the SO_PEERCRED plumbing directly:
// a same-process loopback connection over a Unix socket should report the
// running process's own UID. (A genuine cross-UID rejection can't be
// exercised in-process — it needs a second real user — so this is the
// closest unit-level check available; TestListenUnixEndToEnd covers the
// same-UID accept path end to end.)
func TestPeerUIDMatchesSelf(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "peercred.sock")
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()

	var serverUID uint32
	var serverErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := l.Accept()
		if err != nil {
			serverErr = err
			return
		}
		defer c.Close()
		uc, ok := c.(*net.UnixConn)
		if !ok {
			serverErr = fmt.Errorf("accepted conn is %T, not *net.UnixConn", c)
			return
		}
		serverUID, serverErr = peerUID(uc)
	}()

	c, err := net.Dial("unix", sockPath)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	c.Close()
	<-done

	if serverErr != nil {
		t.Fatalf("peerUID: %v", serverErr)
	}
	if want := uint32(os.Getuid()); serverUID != want {
		t.Fatalf("peerUID = %d, want %d (os.Getuid())", serverUID, want)
	}
}

// TestListenUnixRecoversStaleSocket checks removeStaleSocket's core
// promise: a leftover socket file from an earlier, uncleanly-exited
// ListenUnix (no live listener behind it) doesn't block rebinding the
// same path.
func TestListenUnixRecoversStaleSocket(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "stale.sock")

	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	l.Close() // closes the listener but leaves sockPath's file on disk

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l2, err := ListenUnix(ctx, sockPath, memfs.New())
	if err != nil {
		t.Fatalf("ListenUnix over a stale socket: %v", err)
	}
	l2.Close()
}

// TestListenUnixRefusesWhenAlreadyListening checks the other half of
// removeStaleSocket's dial-first check: a socket with a live listener
// behind it must never be silently unlinked and stolen.
func TestListenUnixRefusesWhenAlreadyListening(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "live.sock")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l1, err := ListenUnix(ctx, sockPath, memfs.New())
	if err != nil {
		t.Fatalf("first ListenUnix: %v", err)
	}
	defer l1.Close()

	if _, err := ListenUnix(ctx, sockPath, memfs.New()); err == nil {
		t.Fatal("expected a second ListenUnix on the same live path to fail")
	}
}

func readAll(ctx context.Context, f server.File) ([]byte, error) {
	var buf bytes.Buffer
	tmp := make([]byte, 4096)
	var offset int64
	for {
		n, err := f.Read(ctx, offset, tmp)
		if n > 0 {
			buf.Write(tmp[:n])
			offset += int64(n)
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return buf.Bytes(), err
		}
		if n == 0 {
			break
		}
	}
	return buf.Bytes(), nil
}

func writeMemFile(fs server.FileSystem, name string, content []byte) error {
	ctx := context.Background()
	root, err := fs.Attach(ctx, "test", "")
	if err != nil {
		return err
	}
	f, err := root.Create(ctx, name, 0644, p9.OWRITE)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(ctx, 0, content)
	return err
}

func readMemFile(fs server.FileSystem, name string) ([]byte, error) {
	ctx := context.Background()
	root, err := fs.Attach(ctx, "test", "")
	if err != nil {
		return nil, err
	}
	f, err := root.Walk(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := f.Open(ctx, p9.OREAD); err != nil {
		return nil, err
	}
	defer f.Close()
	return readAll(ctx, f)
}

// TestListenUnixServesOnlyASubtree drives ns.Subtree through a real 9P
// client/server round trip, not just direct File calls: a peer dialing a
// `-listen-root /work -listen-ro` style listener sees /work as its whole
// namespace, can't reach a sibling bind by name or by "..", and can't write.
func TestListenUnixServesOnlyASubtree(t *testing.T) {
	work, secret := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(work, "sub"), 0755)
	os.WriteFile(filepath.Join(work, "top.txt"), []byte("top"), 0644)
	os.WriteFile(filepath.Join(secret, "key.txt"), []byte("hunter2"), 0644)
	namespace := nsfs.New()
	for path, dir := range map[string]string{"/work": work, "/secret": secret} {
		fs, err := dirfs.New(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := namespace.BindFS(fs, "", path, ns.Replace); err != nil {
			t.Fatal(err)
		}
	}

	sockPath := filepath.Join(t.TempDir(), "sub.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := ListenUnix(ctx, sockPath, namespace.Subtree("/work", true))
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	defer l.Close()
	conn, err := Dial(ctx, sockPath)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()
	root, err := conn.FS().Attach(ctx, "9sh", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}

	f, err := root.Walk(ctx, "top.txt")
	if err != nil {
		t.Fatalf("walk top.txt: %v", err)
	}
	if err := f.Open(ctx, p9.OREAD); err != nil {
		t.Fatalf("open: %v", err)
	}
	if got, _ := readAll(ctx, f); string(got) != "top" {
		t.Fatalf("top.txt = %q", got)
	}
	f.Close()

	for _, name := range []string{"secret", "work", ".."} {
		up, err := root.Walk(ctx, name)
		if err == nil && name != ".." {
			t.Errorf("walk %q from the served root succeeded", name)
		}
		if err == nil && name == ".." {
			// ".." is allowed (a root is its own parent) but must not lead out.
			if _, err := up.Walk(ctx, "secret"); err == nil {
				t.Error("'..' from the served root reached /secret")
			}
		}
	}

	w, err := root.Walk(ctx, "top.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Open(ctx, p9.OWRITE); err == nil {
		t.Error("write open through a read-only served subtree succeeded")
	}
	w.Close()
	if _, err := root.Create(ctx, "new.txt", 0644, p9.OWRITE); err == nil {
		t.Error("create through a read-only served subtree succeeded")
	}
}

// TestBoundRemoteDirectoryListsThroughNamespace is the regression test for
// a bound remote directory listing as empty: nsFile.listLocalDir reads a
// bound layer's root via ns.ReadDirEntries, which never calls Open, and
// the layer error was then swallowed -- so ls("/n/x/*") came back [] for a
// Unix-socket-dialed server (9ed) even though the server had entries.
func TestBoundRemoteDirectoryListsThroughNamespace(t *testing.T) {
	fs := memfs.New()
	if err := writeMemFile(fs, "tag", []byte("x")); err != nil {
		t.Fatalf("seeding memfs: %v", err)
	}
	if err := writeMemFile(fs, "goto", []byte("y")); err != nil {
		t.Fatalf("seeding memfs: %v", err)
	}

	sockPath := filepath.Join(t.TempDir(), "list.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := ListenUnix(ctx, sockPath, fs)
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	defer l.Close()
	conn, err := Dial(ctx, sockPath)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	namespace := nsfs.New()
	if err := namespace.BindFS(conn.FS(), "", "/i/9ed", ns.Replace); err != nil {
		t.Fatalf("bind: %v", err)
	}
	root, err := namespace.Attach(ctx, "9sh", "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	dir, err := root.Walk(ctx, "i")
	if err != nil {
		t.Fatalf("walk i: %v", err)
	}
	dir, err = dir.Walk(ctx, "9ed")
	if err != nil {
		t.Fatalf("walk 9ed: %v", err)
	}
	// Listed twice: the second read reuses the layer's cached, already
	// lazily-opened root.
	for range 2 {
		entries, err := ns.ReadDirEntries(ctx, dir)
		if err != nil {
			t.Fatalf("ReadDirEntries: %v", err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name)
		}
		sort.Strings(names)
		if got := strings.Join(names, ","); got != "goto,tag" {
			t.Fatalf("listing = %q, want goto,tag", got)
		}
	}
}

// A namespace's layer ids are its own: a peer dialing a served namespace
// must see dev 0 on the wire (as a 9P server should), and stamp its own id
// when it binds the connection -- Plan 9's mount driver does the same.
func TestServedNamespaceSendsNoDevAndPeerStampsItsOwn(t *testing.T) {
	work := t.TempDir()
	os.MkdirAll(filepath.Join(work, "sub"), 0755)
	os.WriteFile(filepath.Join(work, "sub", "f.txt"), []byte("x"), 0644)
	fs, err := dirfs.New(work)
	if err != nil {
		t.Fatal(err)
	}
	// Burn a few layer ids so the server's and the peer's can't coincide.
	server := nsfs.New()
	for _, dst := range []string{"/pad1", "/pad2", "/pad3"} {
		server.BindFS(memfs.New(), "", dst, ns.Replace)
	}
	server.BindFS(fs, "", "/work", ns.Replace)
	serverDev := server.Binds()[3].Dev
	if serverDev == 0 {
		t.Fatal("precondition: served layer should have a dev")
	}

	sockPath := filepath.Join(t.TempDir(), "dev.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := ListenUnix(ctx, sockPath, server)
	if err != nil {
		t.Fatalf("ListenUnix: %v", err)
	}
	defer l.Close()
	conn, err := Dial(ctx, sockPath)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer conn.Close()

	// Straight off the wire: no dev, in a listing or a Stat.
	remoteRoot, err := conn.FS().Attach(ctx, "9sh", "")
	if err != nil {
		t.Fatal(err)
	}
	wireDir, err := remoteRoot.Walk(ctx, "work")
	if err != nil {
		t.Fatal(err)
	}
	entries, err := ns.ReadDirEntries(ctx, wireDir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("listing /work over the wire: %v, %d entries", err, len(entries))
	}
	for _, e := range entries {
		if e.Dev != 0 {
			t.Errorf("wire entry %s carries dev %d, want 0", e.Name, e.Dev)
		}
	}
	sub, err := wireDir.Walk(ctx, "sub")
	if err != nil {
		t.Fatal(err)
	}
	if st, err := sub.Stat(ctx); err != nil || st.Dev != 0 {
		t.Errorf("wire Stat(/work/sub) dev = %d (err %v), want 0", st.Dev, err)
	}

	// Bound on the peer, the same files carry the peer's own layer id.
	peer := nsfs.New()
	peer.BindFS(memfs.New(), "", "/pad", ns.Replace)
	if err := peer.BindFS(conn.FS(), "", "/n/srv", ns.Replace); err != nil {
		t.Fatal(err)
	}
	peerDev := peer.Binds()[1].Dev
	root, err := peer.Attach(ctx, "9sh", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, parts := range [][]string{{"n", "srv", "work"}, {"n", "srv", "work", "sub"}} {
		dir := root
		for _, p := range parts {
			if dir, err = dir.Walk(ctx, p); err != nil {
				t.Fatal(err)
			}
		}
		got, err := ns.ReadDirEntries(ctx, dir)
		if err != nil || len(got) == 0 {
			t.Fatalf("listing %v: %v, %d entries", parts, err, len(got))
		}
		for _, e := range got {
			if e.Dev != peerDev {
				t.Errorf("%v/%s: dev = %d, want the peer's own %d", parts, e.Name, e.Dev, peerDev)
			}
		}
	}
}

// dial(addr, fingerprint) and the TUI's no-prompt mode (DialOptions).
func TestDialOptionsFingerprintAndNoPrompt(t *testing.T) {
	serverID := loadIdentity(t, "server")
	clientID := loadIdentity(t, "client")
	authorized := auth.AuthorizedPeers{clientID.Fingerprint(): auth.PermRead}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l, err := listen(ctx, serverID, authorized, nil, "127.0.0.1:0", memfs.New())
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()
	fp := serverID.Fingerprint()

	// No prompt, no fingerprint: refused, and the error says how to go on.
	knownPath := filepath.Join(t.TempDir(), "known-peers")
	_, err = dialTCPOpts(ctx, clientID, knownPath, auth.KnownPeers{}, addr, DialOptions{})
	if err == nil {
		t.Fatal("a new peer with no prompt and no fingerprint must be refused")
	}
	for _, want := range []string{fp, "9sh -fingerprint", "dial("} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q should mention %q", err, want)
		}
	}
	if known, _ := auth.LoadKnownPeers(knownPath); len(known) != 0 {
		t.Fatal("a refused peer was remembered")
	}

	// A wrong fingerprint: refused, even with a prompt that would say yes.
	_, err = dialTCPOpts(ctx, clientID, knownPath, auth.KnownPeers{}, addr,
		DialOptions{Fingerprint: strings.Repeat("0", 64), Prompt: strings.NewReader("yes\n")})
	if err == nil || !strings.Contains(err.Error(), "fingerprint mismatch") {
		t.Fatalf("wrong fingerprint: err %v, want a mismatch refusal", err)
	}

	// The right one (any case, stray spaces): connects without asking and pins it.
	conn, err := dialTCPOpts(ctx, clientID, knownPath, auth.KnownPeers{}, addr,
		DialOptions{Fingerprint: "  " + strings.ToUpper(fp) + "\n"})
	if err != nil {
		t.Fatalf("right fingerprint: %v", err)
	}
	conn.Close()
	known, err := auth.LoadKnownPeers(knownPath)
	if err != nil || known[addr] != fp {
		t.Fatalf("known-peers after pinning = %v (err %v), want %s pinned", known, err, fp)
	}

	// Pinned now: later dials need neither prompt nor fingerprint.
	conn, err = dialTCPOpts(ctx, clientID, knownPath, known, addr, DialOptions{})
	if err != nil {
		t.Fatalf("dial after pinning: %v", err)
	}
	conn.Close()
}

func TestDialWithFingerprintRejectsUnixSocket(t *testing.T) {
	if _, err := DialWith(context.Background(), "/tmp/nonexistent.sock", DialOptions{Fingerprint: "ab"}); err == nil ||
		!strings.Contains(err.Error(), "Unix socket") {
		t.Fatalf("err = %v, want a Unix-socket refusal", err)
	}
}
