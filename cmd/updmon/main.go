// Lighthouse watches a homelab for pending updates. One static binary, one container, read-only by default.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"flag"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	_ "time/tzdata" // zone database inside the binary: the scratch image has none

	"github.com/faithbhasi/homelab-dashboard/internal/hapush"
	"github.com/faithbhasi/homelab-dashboard/internal/oidc"
	"github.com/faithbhasi/homelab-dashboard/internal/runner"
	"github.com/faithbhasi/homelab-dashboard/internal/secrets"
	"github.com/faithbhasi/homelab-dashboard/internal/store"
	"github.com/faithbhasi/homelab-dashboard/internal/web"
)

var version = "dev"

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	health := flag.Bool("healthcheck", false, "probe the local server and exit 0/1 (for the container HEALTHCHECK)")
	flag.Parse()
	addr := env("UPDMON_ADDR", ":8080")
	tlsMode := env("UPDMON_TLS", "self-signed") // self-signed | off | files
	if *health {
		os.Exit(probe(addr, tlsMode != "off"))
	}

	// Keep memory small: the dashboard is tiny, so collect early.
	debug.SetGCPercent(50)
	if lim := env("UPDMON_MEMLIMIT_MB", "80"); lim != "" {
		if n, err := strconv.Atoi(lim); err == nil && n > 0 {
			debug.SetMemoryLimit(int64(n) << 20)
		}
	}

	dataDir := env("UPDMON_DATA", "/data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		log.Fatalf("data directory: %v", err)
	}
	// A bind-mounted folder owned by root is the usual reason the container cannot save anything.
	// Say so plainly instead of failing later with a database error.
	if f, err := os.CreateTemp(dataDir, ".write-test-*"); err != nil {
		log.Fatalf("cannot write to %s (%v). The container runs as user 65532: for a bind mount run `chown -R 65532:65532 <host folder>`, or use a named volume (-v lighthouse-data:%s)", dataDir, err, dataDir)
	} else {
		f.Close()
		os.Remove(f.Name())
	}
	if dataIsEphemeral(dataDir) {
		log.Printf("WARNING: %s is not a mounted volume, so your settings are lost when this container is recreated or updated. Start it with -v lighthouse-data:%s", dataDir, dataDir)
	}
	if tz := os.Getenv("TZ"); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			time.Local = loc
		}
	}
	box, created, err := secrets.OpenBox(dataDir)
	if err != nil {
		log.Fatalf("master key: %v", err)
	}
	if created {
		log.Printf("created a new master key. Back it up separately from the database: without it stored credentials cannot be read.")
	}
	// A large upload waits in a file. In the container /tmp is memory, which is capped, so use the data disk.
	tmp := filepath.Join(dataDir, ".tmp")
	os.RemoveAll(tmp) // left by a run that was cut off
	if err := os.Mkdir(tmp, 0o700); err != nil {
		log.Fatalf("data folder: %v", err)
	}
	os.Setenv("TMPDIR", tmp)
	dbPath := filepath.Join(dataDir, "updmon.db")
	if ok, err := store.ApplyRestore(dataDir, dbPath, time.Now()); err != nil {
		log.Printf("the backup was not restored, the settings are as they were: %v", err)
	} else if ok {
		log.Printf("restored a backup. The settings from before are kept under %s", filepath.Join(dataDir, "backups"))
	}
	st, err := store.Open(dbPath)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer st.Close()

	vault := secrets.NewVault()
	rn := runner.New(st, box)
	srv, err := web.New(st, box, rn, vault, version)
	if err != nil {
		log.Fatalf("web: %v", err)
	}
	srv.DataDir = dataDir
	srv.Secure = tlsMode != "off"
	srv.TrustProxy = env("UPDMON_TRUST_PROXY", "") == "1"
	srv.Patch = web.NewPatchUI(st, box, vault, rn)

	// Optional: phone approval through a Home Assistant webhook (off unless both are set).
	push, err := hapush.New(hapush.Config{WebhookURL: os.Getenv("UPDMON_HA_PUSH_URL"), Secret: os.Getenv("UPDMON_HA_PUSH_SECRET")})
	if err != nil {
		log.Fatalf("phone approval: %v", err)
	}
	if push.Enabled() {
		srv.Push = push
		srv.Mount("POST /hook/ha-push", push.Callback())
		log.Printf("phone approval through Home Assistant is configured (test it under Settings before relying on it)")
	}
	// Optional: single sign-on (off unless an issuer is set).
	sso, err := oidc.New(oidc.Config{Issuer: os.Getenv("UPDMON_OIDC_ISSUER"), ClientID: os.Getenv("UPDMON_OIDC_CLIENT_ID"),
		ClientSecret: os.Getenv("UPDMON_OIDC_CLIENT_SECRET"), RedirectURL: os.Getenv("UPDMON_OIDC_REDIRECT_URL"),
		Allowed: strings.Split(os.Getenv("UPDMON_OIDC_ALLOWED"), ","), Secure: srv.Secure})
	if err != nil {
		log.Fatalf("single sign-on: %v", err)
	}
	if sso.Enabled() {
		srv.OIDC = sso
		log.Printf("single sign-on is enabled for %s", os.Getenv("UPDMON_OIDC_ISSUER"))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var again atomic.Bool
	srv.Restart = func() { again.Store(true); stop() }
	st.FailInterruptedScriptRuns()
	rn.Recover()
	srv.Sched.Engine.Recover()
	go rn.Schedule(ctx)
	go rn.LiveLoop(ctx)
	srv.Sched.Notify = rn.Alert
	go srv.Sched.Run(ctx)
	st.Prune(time.Now())
	st.PruneJobs(time.Now())
	backupDir := filepath.Join(dataDir, "backups")
	daily := func() {
		if made, err := st.BackupDaily(backupDir, time.Now()); err != nil {
			log.Printf("backup failed: %v", err)
		} else if made {
			log.Printf("saved a daily snapshot of the settings under %s", backupDir)
		}
	}
	daily()
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for tick := 1; ; tick++ {
			select {
			case <-ctx.Done():
				vault.WipeAll()
				return
			case <-t.C:
				vault.Reap()
				st.PurgeSessions()
				srv.ReconcileHandoffs()
				if tick%60 == 0 {
					st.Prune(time.Now())
				}
				if tick%30 == 0 {
					daily() // cheap: does nothing unless the date changed
				}
			}
		}
	}()

	hs := &http.Server{Addr: addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 1 << 16}

	if code := srv.SetupCode(); code != "" {
		log.Printf("FIRST RUN: open the dashboard and create the administrator account. Setup code: %s", code)
	}
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		wait := 15 * time.Second
		if again.Load() { // nothing runs during a restore, only open pages listening for news
			wait = 2 * time.Second
		}
		c, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		hs.Shutdown(c)
	}()
	log.Printf("Lighthouse %s listening on %s (tls=%s)", version, addr, tlsMode)
	switch tlsMode {
	case "off":
		err = hs.ListenAndServe()
	case "files":
		err = hs.ListenAndServeTLS(env("UPDMON_TLS_CERT", ""), env("UPDMON_TLS_KEY", ""))
	default:
		var cert tls.Certificate
		if cert, err = selfSigned(dataDir); err == nil {
			hs.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
			err = hs.ListenAndServeTLS("", "")
		}
	}
	if err != nil && err != http.ErrServerClosed {
		log.Fatalf("server: %v", err)
	}
	// ListenAndServe returns as soon as Shutdown starts. Wait for it to finish, so a request that is
	// part-way (arming an update, say) is completed instead of being cut off.
	<-drained
	if again.Load() {
		st.Close()
		exe, err := os.Executable()
		if err == nil {
			err = syscall.Exec(exe, os.Args, os.Environ()) // same process number, so the container keeps running
		}
		log.Fatalf("could not start again by itself, restart the container: %v", err)
	}
}

// selfSigned loads, or creates once, a certificate for the dashboard itself.
func selfSigned(dir string) (tls.Certificate, error) {
	cp, kp := filepath.Join(dir, "tls.crt"), filepath.Join(dir, "tls.key")
	if c, err := tls.LoadX509KeyPair(cp, kp); err == nil && (c.Leaf == nil || time.Until(c.Leaf.NotAfter) > 30*24*time.Hour) {
		return c, nil // still good; an old one is replaced below
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 100))
	host, _ := os.Hostname()
	tpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "updmon"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(5, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"localhost", "updmon", host}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return tls.Certificate{}, err
	}
	kb, _ := x509.MarshalECPrivateKey(key)
	if err := os.WriteFile(cp, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return tls.Certificate{}, err
	}
	if err := os.WriteFile(kp, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return tls.Certificate{}, err
	}
	log.Printf("generated a self-signed certificate (%s). Browsers will warn once; put a reverse proxy in front for a trusted one.", cp)
	return tls.LoadX509KeyPair(cp, kp)
}

func probe(addr string, useTLS bool) int {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 1
	}
	scheme := "http"
	tr := &http.Transport{}
	if useTLS {
		scheme = "https"
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} // loopback probe of our own certificate
	}
	c := &http.Client{Timeout: 4 * time.Second, Transport: tr}
	resp, err := c.Get(fmt.Sprintf("%s://127.0.0.1:%s/healthz", scheme, port))
	if err != nil {
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return 1
	}
	return 0
}
