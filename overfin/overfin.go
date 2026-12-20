// Package overfin is Overfin's backend: the server of its libraries to its
// apps, with every feature built in. cmd/overfin-backend runs it with
// overfin-web, Overfin's own web client, as the site it serves to its
// gateway (cmd/overfin-gateway).
package overfin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/msfp-io/msfp-go/describe"
	"github.com/msfp-io/msfp-go/wire"
	"github.com/overfin/server/internal/admin"
	"github.com/overfin/server/internal/api"
	"github.com/overfin/server/internal/catalog"
	"github.com/overfin/server/internal/config"
	"github.com/overfin/server/internal/connector"
	"github.com/overfin/server/internal/cookie"
	"github.com/overfin/server/internal/copies"
	"github.com/overfin/server/internal/delivery"
	"github.com/overfin/server/internal/emails"
	"github.com/overfin/server/internal/files"
	"github.com/overfin/server/internal/gpu"
	"github.com/overfin/server/internal/images"
	"github.com/overfin/server/internal/imdb"
	"github.com/overfin/server/internal/index"
	"github.com/overfin/server/internal/keys"
	"github.com/overfin/server/internal/link"
	"github.com/overfin/server/internal/marks"
	"github.com/overfin/server/internal/media"
	"github.com/overfin/server/internal/notices"
	"github.com/overfin/server/internal/oidc"
	"github.com/overfin/server/internal/outbound"
	"github.com/overfin/server/internal/playback"
	"github.com/overfin/server/internal/previews"
	"github.com/overfin/server/internal/proof"
	"github.com/overfin/server/internal/ratings"
	"github.com/overfin/server/internal/seal"
	"github.com/overfin/server/internal/store"
	"github.com/overfin/server/internal/subtitles"
	"github.com/overfin/server/internal/tmdb"
	"github.com/overfin/server/internal/walk"
	"github.com/overfin/server/internal/watchlist"
)

// builtinSite is the web client this build includes, if any.
var builtinSite fs.FS

// Version is set at build time with
// -ldflags "-X github.com/overfin/server/overfin.Version=…" (Dockerfile).
var Version = "dev"

// RunBackend runs Overfin as its backend, in the overfin-backend image:
// with its ffmpeg beside it, serving the site to its gateway over the
// link, the control panel on its own listener for private addresses only.
// site is its web client when the configuration leaves [site] serve at
// "builtin" (nil for none). It exits when Overfin stops. Command-line
// flags are parsed here.
func RunBackend(site fs.FS) {
	builtinSite = site
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); errors.Is(err, errCheckFailed) {
		os.Exit(1) // what's wrong is already said, in plain words
	} else if err != nil {
		logger.Error("fatal", "err", err)
		os.Exit(1)
	}
}

// pairBackend starts pairing the backend with its gateway, and prints the
// code to give the gateway.
func pairBackend(dir, address, serverName string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := link.NewBackend(dir, Version, http.NotFoundHandler(), slog.New(slog.DiscardHandler))
	if err != nil {
		return err
	}
	code, err := b.Pair(address, serverName)
	if err != nil {
		return err
	}
	fmt.Printf("Pairing code for the gateway at %s:\n\n  %s\n\nSet it on the gateway as OVERFIN_PAIRING and start it again; this backend pairs at its next attempt.\n", address, code)
	return nil
}

// unpairBackend forgets the remote gateway.
func unpairBackend(dir string) error {
	b, err := link.NewBackend(dir, Version, http.NotFoundHandler(), slog.New(slog.DiscardHandler))
	if err != nil {
		return err
	}
	addr, err := b.Unpair()
	if err != nil {
		return err
	}
	if addr == "" {
		fmt.Println("No remote gateway was paired.")
		return nil
	}
	fmt.Printf("The gateway at %s is forgotten; the running backend stops reaching it at its next attempt.\n", addr)
	return nil
}

// oldLocalGateway is where the one-machine compose file of earlier
// versions had the backend reach the gateway beside it, over the link.
const oldLocalGateway = "gateway:8444"

// dropOldLocalPairing forgets that pairing once the gateway beside the
// backend is on the socket (OVERFIN_LOCAL_SOCKET, without
// OVERFIN_GATEWAY_ADDRESS): that gateway no longer listens for the link,
// and the backend would otherwise keep trying it, its federation sent
// there in vain.
func dropOldLocalPairing(lb *link.Backend, logger *slog.Logger) error {
	if os.Getenv("OVERFIN_LOCAL_SOCKET") == "" || os.Getenv("OVERFIN_GATEWAY_ADDRESS") != "" {
		return nil
	}
	if addr, err := lb.Address(); err != nil || addr != oldLocalGateway {
		return err
	}
	if _, err := lb.Unpair(); err != nil {
		return err
	}
	logger.Info("link: the gateway beside the backend is now on the socket: its former pairing is forgotten", "address", oldLocalGateway)
	return nil
}

// autoPair pairs the backend with the gateway beside it, on one machine
// (the one-machine compose file): OVERFIN_GATEWAY_ADDRESS names the gateway,
// OVERFIN_PAIRING_FILE a file on a volume only the two share. Unpaired and
// with no code waiting, the backend makes one and writes it there; the
// gateway reads it; once they're paired, the file goes.
func autoPair(lb *link.Backend, logger *slog.Logger) error {
	addr, file := os.Getenv("OVERFIN_GATEWAY_ADDRESS"), os.Getenv("OVERFIN_PAIRING_FILE")
	if addr == "" || file == "" {
		return nil
	}
	lb.OnPaired = func() {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			logger.Warn("link: the shared pairing code couldn't be deleted", "err", err)
		}
	}
	paired, pending, err := lb.State()
	if err != nil || paired || pending {
		return err
	}
	code, err := lb.Pair(addr, os.Getenv("OVERFIN_GATEWAY_SERVER_NAME"))
	if err != nil {
		return err
	}
	logger.Info("link: pairing with the gateway beside it, through the shared volume", "address", addr)
	return os.WriteFile(file, []byte(code+"\n"), 0o600)
}

// firstKey generates the secret key when none was given and none was
// generated yet, for a database that doesn't exist yet only. An existing
// database without its key is a lost key, not a first start: a new key
// couldn't read it, so Overfin stops, unless it's recovering from exactly
// that (-recover-tokens).
func firstKey(cfg *config.Config, recovering bool, logger *slog.Logger) error {
	_, err := os.Stat(cfg.Storage.Path)
	if !errors.Is(err, fs.ErrNotExist) && !recovering {
		return fmt.Errorf("no secret key: OVERFIN_SECRET_KEY isn't set and %s doesn't exist, but the database "+
			"does. Restore the key from your backup; if it's lost for good, run overfin -recover-tokens once "+
			"to make a new one (profiles keep their history; PINs, logins and federation are reset)", config.KeyFile)
	}
	key, err := config.GenerateKey()
	if err != nil {
		return err
	}
	cfg.Secrets.Key = key
	logger.Warn("generated a new secret key: back it up, apart from the database", "file", config.KeyFile)
	return nil
}

func run(logger *slog.Logger) error {
	// Everything Overfin creates (database, cache) is readable by its own
	// user only.
	syscall.Umask(0o077)

	defaultPath := os.Getenv("OVERFIN_CONFIG")
	if defaultPath == "" {
		defaultPath = "/etc/overfin/overfin.toml"
	}
	configPath := flag.String("config", defaultPath, "path to the configuration file")
	recoverTokens := flag.Bool("recover-tokens", false,
		"after the secret key was lost: reset PINs, logins and federation, accept the current key, then exit")
	importFlag := flag.Bool("import-people", false,
		"before moving to managed sign-in: let everyone the identity provider ([connector]) has sign in with their email, keeping their accounts, then exit")
	passwordFor := flag.String("set-password", "",
		"set a new password for this email (managed sign-in), read from the terminal, then exit; for an admin locked out")
	check := flag.Bool("check", false,
		"test the configuration, the secret key and the identity provider, say what's wrong, then exit; changes nothing")
	panelPassword := flag.Bool("set-panel-password", false,
		"make or change the control panel's own login (a username and a password, read from the terminal), then exit")
	pair := flag.String("pair", "", "pair with the gateway at this host:port: prints a one-time code to set on the gateway (OVERFIN_PAIRING), then exits")
	serverName := flag.String("server-name", "", "with -pair: the name sent to the gateway in TLS, when a proxy in front of it routes on names (default: the address's host)")
	unpair := flag.Bool("unpair", false, "forget the remote gateway (the one paired with -pair), then exit; the gateway beside the backend stays")
	flag.Parse()

	getenv := os.Getenv
	if path := getenv("OVERFIN_KEY_FILE"); path != "" {
		config.KeyFile = path
	}

	// Without a file at the default place, the defaults: a start needs no
	// configuration at all. A file named on purpose must exist.
	if *configPath == defaultPath && !fileExists(defaultPath) {
		*configPath = ""
	}
	if *check {
		return checkSetup(*configPath, getenv, os.Stdout)
	}
	cfg, err := config.Load(*configPath, getenv)
	if err != nil {
		return err
	}
	files.Own = ownFolders(cfg, *configPath, getenv)
	// Addresses paired servers give: this machine's own only when the
	// operator allows it (SECURITY.md rule 136). On a gateway, its egress
	// for the backend follows the same.
	outbound.AllowLoopback(cfg.Federation.AllowLoopback)
	// Plain http between servers: a test setting outside MSFP, which is
	// HTTPS only, never for a server in use.
	wire.AllowPlainHTTPForTests(cfg.Federation.TestPlainHTTP)
	if cfg.Federation.TestPlainHTTP {
		logger.Warn("federation: test_plain_http is on: plain http pairings are accepted, for testing only; turn it off on a server in use")
	}
	linkDir := filepath.Join(filepath.Dir(cfg.Storage.Path), "link")
	if *pair != "" {
		return pairBackend(linkDir, *pair, *serverName)
	}
	if *unpair {
		return unpairBackend(linkDir)
	}
	if cfg.Secrets.Key == nil {
		if err := firstKey(cfg, *recoverTokens, logger); err != nil {
			return err
		}
	}

	k, err := keys.Derive(cfg.Secrets.Key)
	if err != nil {
		return err
	}
	box, err := seal.New(k.TokenEncryption)
	if err != nil {
		return err
	}
	db, err := store.Open(context.Background(), cfg.Storage.Path, box)
	if err != nil {
		return err
	}
	defer db.Close()
	if copied := db.Backup(); copied != "" {
		logger.Info("the database copied before migrating it", "copy", copied)
	}
	logger.Info("database ready", "path", cfg.Storage.Path)
	if n, err := db.EmailTwins(context.Background()); err != nil {
		return err
	} else if n > 0 {
		logger.Warn("people whose email differs from another's only by an accented letter's case: each still signs in with theirs as typed; "+
			"find them in the control panel's People and change or remove one", "people", n)
	}
	// Titles' ages from their ratings (the table of ages comes with
	// Overfin), and kids profiles' ceilings from before ages, as ages.
	if err := db.RefreshTitleAges(context.Background()); err != nil {
		return err
	}
	if n, err := db.AgesFromCeilings(context.Background()); err != nil {
		return err
	} else if n > 0 {
		logger.Info("kids profiles' rating ceilings became ages", "profiles", n)
	}
	// Images from outside (TMDB, uploads, paired servers'
	// preview sheets) are decoded in worker processes of the backend's
	// own, with memory and time limits: a picture made to harm takes a
	// worker down, not Overfin. From here on, before the branding files
	// below are.
	pool, err := images.Workers(images.DecodeSlots, logger)
	if err != nil {
		return err
	}
	images.SetTransformer(pool.Transform)
	defer pool.Close()
	// Branding files kept as they were uploaded, made Overfin's like every
	// image.
	if err := admin.PrepareBranding(context.Background(), db, logger); err != nil {
		return err
	}
	moduleDBs, err := openModules(context.Background(), db, cfg.Storage.Path, logger)
	if err != nil {
		return err
	}
	defer closeModules(moduleDBs)
	if !*recoverTokens {
		if err := db.CheckKey(context.Background(), k.Check); errors.Is(err, store.ErrWrongKey) {
			return fmt.Errorf("%w. Restore the original key; if it's lost for good, run overfin -recover-tokens once "+
				"with the new key (profiles keep their history; PINs, logins and federation are reset)", err)
		} else if err != nil {
			return err
		}
	}

	if *recoverTokens {
		return runRecovery(cfg, db, k, logger)
	}
	if *importFlag {
		return importPeople(context.Background(), cfg, db, os.Stdout)
	}
	if *passwordFor != "" {
		return setPassword(context.Background(), cfg, db, *passwordFor, os.Stdin, os.Stdout)
	}
	if *panelPassword {
		return setPanelPassword(context.Background(), db, os.Stdin, os.Stdout)
	}

	// Stop cleanly on Ctrl+C or `docker stop`; reload the configuration on
	// SIGHUP (`docker kill -s HUP …`).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)

	// The site and the panel are served now, before Overfin is ready, so
	// the setup page can come first: until then, the site says it's being
	// set up.
	site, panel := newSwap(settingUp), newSwap(http.NotFoundHandler())
	var siteHandler http.Handler = site
	if strings.HasPrefix(cfg.Site.URL, "https://") {
		// Its public address says HTTPS: cookies are HTTPS ones, whatever
		// the proxy in front says, and browsers are told to come back over
		// HTTPS only (they heed that only when it came over HTTPS).
		siteHandler = hsts(cookie.AlwaysSecure(site))
	}
	errc := make(chan error, 4)
	linkCtx, stopLink := context.WithCancel(context.Background())
	defer stopLink()
	// The site is served to its gateway over the link (internal/link),
	// never on a listener of its own.
	lb, err := link.NewBackend(linkDir, Version, siteHandler, logger)
	if err != nil {
		return err
	}
	if err := autoPair(lb, logger); err != nil {
		return err
	}
	if err := dropOldLocalPairing(lb, logger); err != nil {
		return err
	}
	edgeSigner = lb.SignEdge
	lb.Handle("GET "+eventsPath, eventsHandler(db))
	lb.Handle("GET /link/v1/artwork/{id}", http.HandlerFunc(prefetchHandler))
	// Paired servers are reached through the remote gateway, when there's
	// one: peers then see it, never this machine (internal/outbound).
	// Without one, straight from here: the gateway beside it is on this
	// machine anyway.
	outbound.Through(func(ctx context.Context, network, addr string) (net.Conn, error) {
		if paired, _, err := lb.State(); err == nil && paired {
			return lb.DialEgress(ctx, network, addr)
		}
		return outbound.Direct(ctx, network, addr)
	})
	// The gateway beside it (every backend has one): the site on a socket
	// in the volume they share, plain http for the LAN, so without HTTPS's
	// cookies (internal/gateway, Socket); but as the internet has it for
	// requests through a proxy in front (link.Proxied).
	if path := os.Getenv("OVERFIN_LOCAL_SOCKET"); path != "" {
		ln, err := listenSocket(path)
		if err != nil {
			return err
		}
		local := &http.Server{Handler: link.Local(Version, site, siteHandler), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute}
		go func() {
			logger.Info("serving the gateway beside it", "socket", path)
			errc <- local.Serve(ln)
		}()
		defer local.Close()
	} else {
		logger.Warn("no gateway beside the backend (OVERFIN_LOCAL_SOCKET): the LAN has no site while the internet is down")
	}
	go lb.Run(linkCtx)

	// The control panel and the setup wizard, on its own listener, for
	// private addresses only, never on the site (rules 82 and 129).
	a := cfg.Admin
	adminSrv := &http.Server{Addr: a.Listen, Handler: admin.PrivateOnly(panel),
		ReadHeaderTimeout: 10 * time.Second, WriteTimeout: time.Minute, IdleTimeout: 2 * time.Minute}
	go func() {
		logger.Info("control panel listening", "addr", a.Listen, "https", a.TLSCert != "")
		if a.TLSCert != "" {
			errc <- adminSrv.ListenAndServeTLS(a.TLSCert, a.TLSKey)
		} else {
			errc <- adminSrv.ListenAndServe()
		}
	}()
	shutdown := func() error {
		logger.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = adminSrv.Shutdown(shutdownCtx)
		stopLink()
		return nil
	}

	// The setup wizard, until Overfin is set up: the panel's own login,
	// the default language, TMDB's token, and with managed sign-in the
	// first admin.
	managed := cfg.Identity.Mode == "managed"
	haveAdmin := true
	if managed {
		if haveAdmin, err = db.HasAdmin(ctx); err != nil {
			return err
		}
	}
	// The control panel has its own login, made by the setup wizard (or
	// -set-panel-password).
	_, _, havePanelLogin, err := db.PanelAccount(ctx)
	if err != nil {
		return err
	}
	_, _, languagesSet, err := db.Languages(ctx)
	if err != nil {
		return err
	}
	if !haveAdmin || !languagesSet {
		done := make(chan struct{})
		// Private addresses only (the panel's listener): no code.
		setup := &admin.Setup{Logger: logger, Done: func() { close(done) }}
		if !havePanelLogin {
			setup.PanelLogin = db.SetPanelAccount
		}
		if !languagesSet {
			setup.Language = func(ctx context.Context, tag string) error {
				_, err := db.SetLanguages(ctx, []string{tag}, tag)
				return err
			}
		}
		// TMDB's token, unless there's one: the step may be skipped, and
		// titles then have no names or pictures until a token is given.
		if _, ok, err := db.TMDBToken(ctx); err == nil && !ok && cfg.Secrets.TMDBToken == "" {
			setup.TMDB = func(ctx context.Context, token string) (string, error) {
				token = strings.TrimSpace(token)
				if _, err := checkTMDBToken(ctx, db, token); err != nil {
					return "", forPage(err)
				}
				if err := db.SetTMDBToken(ctx, token); err != nil {
					return "", err
				}
				return "TMDB takes the token.", nil
			}
		}
		if !haveAdmin {
			setup.FirstAdmin = func(ctx context.Context, email, hash string) error {
				u, err := db.CreateUser(ctx, email, true)
				if err != nil {
					return err
				}
				return db.SetPassword(ctx, u.Subject, hash)
			}
		}
		logger.Warn("Overfin isn't set up yet: open the control panel's address from your LAN or VPN (port 8081 by default) and finish setting it up",
			"panel", cfg.Admin.Listen)
		panel.set(setup.Handler())
		select {
		case <-done:
		case err := <-errc:
			return err
		case <-ctx.Done():
			return shutdown()
		}
		site.set(settingUp)
	}

	sh, err := newShared(cfg, db, moduleDBs, k, logger)
	if err != nil {
		return err
	}
	// On the way out, the background work (keepers, the walker,
	// federation) ends before the databases close: its writes in flight
	// finish rather than fail.
	defer func() {
		stop()
		if !sh.waitBackground(backgroundGrace) {
			logger.Warn("shutting down: some background work hadn't ended; what it was writing is lost (rolled back)")
		}
	}()
	// Email, as the panel set it, unless the configuration file does.
	if !cfg.Mail.Enabled() {
		if raw, pw, ok, err := db.Mail(ctx); err != nil {
			logger.Warn("email's settings can't be read: set email up again in the control panel", "err", err)
		} else if ok {
			var m config.Mail
			if err := json.Unmarshal(raw, &m); err != nil {
				logger.Warn("email's settings can't be read: set email up again in the control panel", "err", err)
			} else {
				sh.mail.Store(senderFor(m, pw, db))
			}
		}
	}
	// TMDB is asked in the default language's regional tag; an install
	// from before asked in two letters, and fetches its titles again once.
	if changed, err := db.SyncTMDBLanguage(ctx); err != nil {
		logger.Warn("TMDB's language couldn't be brought in line", "err", err)
	} else if changed {
		logger.Info("TMDB is asked in the default language's region now: titles are fetched again")
	}
	// TMDB itself, with the operator's own key, in the default language.
	// Without one, titles have no names or pictures, discovery is off and
	// kids profiles see nothing.
	tmdbToken := cfg.Secrets.TMDBToken
	if tmdbToken == "" {
		if k, ok, err := db.TMDBToken(ctx); err != nil {
			logger.Warn("TMDB's token can't be read: give it again in the control panel", "err", err)
		} else if ok {
			tmdbToken = k
		}
	}
	if tmdbToken != "" {
		if c, err := tmdbClient(db, tmdbToken); err == nil {
			sh.tmdb = c
		} else {
			logger.Warn("TMDB's token isn't a read access token: give it again in the control panel")
		}
	} else {
		logger.Warn("no TMDB token: titles have no names or pictures, discovery is off and kids profiles see nothing; give one in the control panel (Server, TMDB)")
	}
	// What TMDB says about the library's titles, kept in the background
	// (started below) and fetched on demand by the site's pages, which is
	// why it exists before them. Its source is the gateway's, once there is
	// one.
	var gw *gateway
	// Seek-bar previews, made by Overfin (package previews), by file.
	// The libraries' folders: the only files the backend reads (rule 78).
	libraryFolders := libraryFolders(db)
	// Whether the libraries' first walk is over: the keepers read the
	// index's files only then (indexedFiles).
	var indexReady atomic.Bool
	if ffmpegPath() != "" {
		st, err := previews.NewStore(filepath.Join(filepath.Dir(cfg.Storage.Path), "previews"))
		if err != nil {
			return err
		}
		sh.previews = &previews.Keeper{Store: st, DB: db, Format: previews.Default, Every: 10 * time.Minute, Logger: logger,
			On:        db.Previews,
			Files:     indexedFiles(db, &indexReady),
			Libraries: libraryFolders,
			Hardware: func(ctx context.Context) []string {
				family, device, err := db.Transcoding(ctx)
				if err != nil {
					return nil
				}
				f, ok := gpu.Find(family)
				if !ok {
					return nil
				}
				return previews.HardwareFor(f.Mode, device)
			},
			Maker: previews.Maker{FFmpeg: ffmpegPath(), Busy: func() bool { return sh.tickets.Transcodes() > 0 }},
			// New sets reach players through the copies: their layouts put
			// on now, not at the copy index's next pass.
			Made: func() {
				sh.copies.Wake()
				if sh.marks != nil {
					sh.marks.Wake()
				}
			}}
	}
	// Intros, recaps and end credits, marked by Overfin with reelmark
	// (package marks), by file, in the background, paused while anything
	// is being converted; reelmark's reads kept beside the database.
	if ffmpegPath() != "" {
		ffmpeg := ffmpegPath()
		sh.marks = &marks.Keeper{DB: db, Every: 10 * time.Minute, Logger: logger, On: db.Marks,
			Files:     indexedFiles(db, &indexReady),
			Libraries: libraryFolders,
			Busy:      func() bool { return sh.tickets.Transcodes() > 0 },
			GPU: func(ctx context.Context) string {
				family, _, err := db.Transcoding(ctx)
				if f, ok := gpu.Find(family); err == nil && ok && f.Mode == "nvenc" {
					return "cuda"
				}
				return ""
			},
			FFmpeg: ffmpeg, FFprobe: filepath.Join(filepath.Dir(ffmpeg), "ffprobe"),
			CacheDir: filepath.Join(filepath.Dir(cfg.Storage.Path), "marks")}
		if sh.previews != nil {
			sh.marks.Previews = sh.previews.Store
		}
	}
	// The copy index: every version as an MSFP copy, its file's headers
	// read by Overfin with the image's ffprobe, in a pass of its own
	// (package copies).
	if ffmpegPath() != "" {
		var layout func(string) (*wire.PreviewLayout, bool)
		if sh.previews != nil {
			layout = func(fp string) (*wire.PreviewLayout, bool) {
				set, ok := sh.previews.Store.Get(fp)
				if !ok {
					return nil, false
				}
				return &wire.PreviewLayout{TileWidth: set.Width, TileHeight: set.Height, Columns: set.Columns, Rows: set.Rows,
					IntervalMs: set.IntervalMs, TileCount: set.Count}, true
			}
		}
		sh.copies = &copies.Keeper{DB: db, CopyKey: sh.keys.CopyID, EtagKey: sh.keys.Etag, Every: 30 * time.Minute, Logger: logger,
			Prober: &describe.Prober{FFprobe: filepath.Join(filepath.Dir(ffmpegPath()), "ffprobe"), Frames: true,
				Nice: 19}, // the lowest priority
			Keyframes: subtitles.Keyframes,
			Files:     indexedFiles(db, &indexReady),
			Libraries: libraryFolders, Layout: layout}
		// Plays of those copies: the file from disk, or remuxed and
		// transcoded by Overfin's ffmpeg (package delivery).
		versionPath := func(ctx context.Context, item, source string) (string, error) {
			f, err := indexedVersion(ctx, db, item, source)
			return f.Path, err
		}
		// A version's files for ffmpeg: a stacked film's parts in order.
		versionParts := func(ctx context.Context, item, source string) ([]string, error) {
			f, err := indexedVersion(ctx, db, item, source)
			if len(f.PartPaths) > 1 {
				return f.PartPaths, err
			}
			return []string{f.Path}, err
		}
		sh.maker = &delivery.FFmpegMaker{FFmpeg: ffmpegPath(), Dir: filepath.Join(cacheRoot(getenv), "deliveries"),
			Path: versionParts, Libraries: libraryFolders, Hardware: hardware(db), Keyframes: db.Keyframes,
			PartLength:    func(ctx context.Context, fp string) (int64, bool, error) { return copies.PartLength(ctx, db, fp) },
			ReadKeyframes: subtitles.Keyframes,
			AudioFrom:     subtitles.AudioFrom,
			SaveKeyframes: func(ctx context.Context, fingerprint string, times []int64) error {
				return db.SetKeyframes(ctx, fingerprint, times, time.Now())
			},
			Logger: logger}
		// An ffmpeg without an encoder Overfin asks for (libfdk_aac, say)
		// fails every run asking it: said once at the start.
		go func() {
			missing, err := delivery.MissingEncoders(ctx, ffmpegPath())
			switch {
			case err != nil:
				logger.Warn("ffmpeg's encoders couldn't be checked", "err", err)
			case len(missing) > 0:
				logger.Warn("ffmpeg lacks encoders Overfin converts with: conversions asking them fail",
					"missing", strings.Join(missing, ","))
			}
		}()
		sh.delivery = &delivery.Executor{
			Maker:     sh.maker,
			Path:      versionPath,
			Libraries: libraryFolders,
			Fingerprint: func(ctx context.Context, item, source string, f *files.File) (string, error) {
				return files.Cache{DB: db}.Fingerprint(ctx, item, source, f, time.Now())
			},
			SubtitleFile: func(ctx context.Context, item, source string, index int) (string, error) {
				f, err := indexedVersion(ctx, db, item, source)
				if err != nil {
					return "", err
				}
				path, ok := f.SubtitleFiles[index]
				if !ok {
					return "", errors.New("overfin: no such subtitle file")
				}
				return path, nil
			},
			// Subtitles are read by Overfin itself, with the image's ffmpeg
			// where its Matroska reader doesn't.
			Subtitles: subtitles.Reader{FFmpeg: ffmpegPath()},
		}
	}
	sh.texts = catalog.NewTexts(func(language string) catalog.TitleSource { return gw.textSource(language) }, db, logger,
		100*time.Millisecond, 3*time.Second)
	sh.titles = catalog.NewTitles(func() catalog.TitleSource { return gw.titleSource() }, db, logger,
		10*time.Minute, 100*time.Millisecond)
	// Federation's engine runs for the whole run; its host plays with the
	// playbacks' handler in use (gw, once built) and wakes TMDB's
	// fetching when a paired server's titles were read.
	sh.fed.ctx = ctx
	// The engine starts inside newGateway, before gw is set: it reads the
	// gateway through built, stored once newGateway returns.
	var built atomic.Pointer[gateway]
	sh.fed.playback = func() (api.Playback, bool) {
		g := built.Load()
		if g == nil {
			return api.Playback{}, false
		}
		b := g.current.Load()
		if b == nil {
			return api.Playback{}, false
		}
		return b.playback, true
	}
	// Titles' certifications, for kids profiles: looked for every 10
	// minutes, a tenth of a second apart. Made before the gateway, whose
	// federation engine may wake it (sh.fed.titles) as soon as it runs.
	sh.ratings = ratings.NewKeeper(func() ratings.Source { return gw.ratingSource() }, db, logger, 10*time.Minute, 100*time.Millisecond)
	sh.fed.titles = func() { sh.titles.Wake(); sh.ratings.Wake() }
	gw, err = newGateway(*configPath, cfg, sh)
	if err != nil {
		return err
	}
	built.Store(gw)
	if sh.marks != nil {
		sh.background(func() { sh.marks.Run(ctx) }) // so does it
	}
	if sh.previews != nil {
		sh.background(func() { sh.previews.Run(ctx) })
	}
	if sh.copies != nil {
		sh.background(func() { sh.copies.Run(ctx) }) // so does it
	}
	if sh.delivery != nil {
		// Deliveries a run before left (stopped or crashed without
		// stopping them) are cleared now (rule 50).
		sh.background(func() { clearDeliveries(ctx, sh.delivery, logger) })
	}
	site.set(gw)

	// Playbacks outlive reloads, so their janitor runs for the whole run,
	// with the playbacks' handler in use at each pass (a bare one crashed
	// Overfin, keeping where an abandoned playback stopped).
	sh.background(func() { api.RunJanitor(ctx, func() api.Playback { return gw.current.Load().playback }) })
	sh.background(func() { purgeExpired(ctx, db, logger) })
	arrivals := &api.WishArrivals{Store: db, Logger: logger}
	if wl := sh.moduleDBs["watchlist"]; wl != nil {
		arrivals.Watch = func(ctx context.Context, profileID, titleID string) error {
			return watchlist.Add(ctx, wl, profileID, titleID)
		}
	}
	// The index: Overfin's reading of its libraries (packages walk and
	// index): the files its walk finds, identified by reelid with
	// Overfin's TMDB data.
	reelidToken := func(ctx context.Context) string {
		if cfg.Secrets.TMDBToken != "" {
			return cfg.Secrets.TMDBToken
		}
		t, _, _ := db.TMDBToken(ctx)
		return t
	}
	cat := &index.Builder{DB: db, Logger: logger,
		Source: &index.Source{Store: db, Fetch: sh.titles,
			Searcher: func() index.Searcher {
				if c, ok := gw.titleSource().(index.Searcher); ok {
					return c
				}
				return nil
			},
			OrderSource: &reelidOrders{token: reelidToken, cache: filepath.Join(filepath.Dir(cfg.Storage.Path), "reelid-orders")}},
		// New titles matched, and their pages fetched, at once; wished
		// titles that arrived leave the wishlists for the watchlists.
		Built: func() {
			sh.titles.Wake()
			if sh.copies != nil {
				sh.copies.Wake() // a new episode's file is read at once
			}
			if sh.marks != nil {
				sh.marks.Wake()
			}
			sh.background(func() {
				if err := arrivals.Settle(ctx); err != nil {
					logger.Error("settling arrived wishes failed", "err", err)
				}
			})
		}}
	// Titles TMDB removed are matched again by the index.
	sh.titles.Rematch = cat.Rematch
	sh.pruneIndex = cat.Prune
	sh.walker = &walk.Walker{Every: 20 * time.Minute, Settle: time.Minute, Logger: logger, Changed: cat.Changed, Again: cat.Again,
		Walked: func() {
			indexReady.Store(true)
			// What a library removed left in the index (before this
			// was done, or while Overfin was stopped) goes.
			sh.background(func() {
				if err := cat.Prune(ctx); err != nil && ctx.Err() == nil {
					logger.Warn("index: a removed library's titles couldn't be taken out; tried again at the next start", "err", err)
				}
			})
			if sh.copies != nil {
				sh.copies.Wake()
			}
			if sh.previews != nil {
				sh.previews.Wake()
			}
			if sh.marks != nil {
				sh.marks.Wake()
			}
		},
		Libraries: func(ctx context.Context) ([]walk.Library, error) {
			libs, err := db.MediaLibraries(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]walk.Library, 0, len(libs))
			for _, l := range libs {
				out = append(out, walk.Library{ID: l.ID, Folders: l.Folders})
			}
			return out, nil
		}}
	cat.Files = sh.walker.Files
	sh.background(func() { sh.walker.Run(ctx) })
	// Titles' certifications (sh.ratings, made before the gateway).
	sh.background(func() { sh.ratings.Run(ctx) })
	// IMDb's data, while the operator has it on: downloaded once a day,
	// beside the database (rule 115).
	imdbData := imdb.NewKeeper(filepath.Join(filepath.Dir(cfg.Storage.Path), "imdb"), db.IMDbOn, logger)
	sh.background(func() { imdbData.Run(ctx) })
	// Discovery's lists, from TMDB: 10 pages (200 titles) per list, every
	// hour.
	sh.lists = catalog.NewLists(gw.tmdbSource, db, logger, time.Hour, 10)
	sh.background(func() { sh.lists.Run(ctx) })
	// With it, each episode's IMDb ID, asked of TMDB once: looked for every
	// 10 minutes, a tenth of a second between requests.
	sh.background(func() {
		(&catalog.EpisodeIMDb{Store: db, Source: gw.episodeIMDbSource, On: db.IMDbOn, Logger: logger,
			Every: 10 * time.Minute, Pause: 100 * time.Millisecond}).Run(ctx)
	})
	// The library's titles from TMDB: looked for every 10 minutes, a tenth
	// of a second between requests.
	sh.background(func() { sh.titles.Run(ctx) })
	// The picks' own lists, from TMDB: once a day.
	sh.background(func() { catalog.NewPicks(gw.pickSource, db, logger, 24*time.Hour, 100*time.Millisecond).Run(ctx) })
	sh.background(func() { sh.texts.Run(ctx) })
	// The logos kept before they were taken only in their language, checked
	// again once, at the titles' pace.
	sh.background(func() {
		(&catalog.Logos{Store: db, Source: gw.logoSource, Logger: logger, Every: 10 * time.Minute, Pause: 100 * time.Millisecond}).Run(ctx)
	})
	// The collections the library's films belong to, with their films.
	sh.background(func() {
		(&catalog.Collections{Store: db, Source: gw.collectionSource, Titles: sh.titles, Logger: logger,
			Every: 15 * time.Minute, Pause: 100 * time.Millisecond}).Run(ctx)
	})
	// With Pocket ID, Overfin sets up its own client and groups there.
	// A reload that changes it sets it up again (and stops this, if it's
	// still trying: it would give Pocket ID the old values).
	if cn := cfg.Connector; cn.Kind == "pocketid" && cfg.OIDC.Enabled() {
		pctx, stopSetup := context.WithCancel(ctx)
		gw.mu.Lock()
		gw.stopPocketID = stopSetup
		gw.mu.Unlock()
		sh.background(func() { setUpPocketID(pctx, cfg, logger) })
	}
	// The library's artwork, kept on disk next to the database.
	sh.background(func() {
		(&catalog.LibraryArtwork{Store: db, Images: sh.images, Logger: logger, Every: time.Hour}).Run(ctx)
	})
	// Episodes TMDB has no picture for: a frame of their video, taken by
	// Overfin with the image's ffmpeg, from the main version's file
	// (the one whose ID is the item's), opened through the libraries'
	// checks.
	sh.background(func() {
		(&catalog.EpisodeFrames{Store: db, Images: sh.images, Logger: logger, Every: time.Hour,
			Frame: func(ctx context.Context, item string, at float64) ([]byte, error) {
				id, err := media.NormalizeID(item)
				if err != nil {
					return nil, err
				}
				v, err := indexedMain(ctx, db, id)
				if err != nil {
					return nil, err
				}
				libs, err := libraryFolders(ctx)
				if err != nil {
					return nil, err
				}
				file, err := libs.Open(v.Path)
				if err != nil {
					return nil, err
				}
				defer file.Close()
				// Tone mapped when the copy's picture is HDR (its probe).
				hdr := false
				if c, ok, err := db.CopyOf(ctx, v.ItemID, v.SourceID); err == nil && ok && c.Facts.Video != nil {
					hdr = c.Facts.Video.HighDynamicRange()
				}
				return previews.Frame(ctx, ffmpegPath(), file.File, at, hdr)
			}}).Run(ctx)
	})
	sh.background(func() { sh.notices.Run(ctx) })

	// The control panel: its own login, on its own listener, private
	// addresses only; the site's accounts never open it.
	{
		p := &admin.Panel{Version: Version, Features: gw, Modules: gw, Libraries: newLibraries(gw), Transcoding: gw, Catalog: cat, Logger: logger,
			TMDB: func() bool { return gw.tmdbSource() != nil }, TMDBTokens: gw,
			Engine:     sh.fed.current,
			Uncallable: gw,
			// A new language: artwork and discovery's lists, read again now.
			OnLanguage: func() { sh.titles.Wake(); sh.lists.Wake() },
			Store:      db, Provisioner: gw.Provisioner, Interests: gw.Interests, VisibleWishes: gw.VisibleWishes, Playing: gw, Notices: sh.notices, IMDb: imdbData,
			// Pairing codes by email, whenever the SMTP server is set.
			CodeMail:     gw,
			FedChanges:   &sh.fedChanges,
			PanelAccount: db.PanelAccount, Directory: admin.Users{Store: db}}
		if managed {
			p.People, p.Mail = gw, gw
		}
		if sh.marks != nil {
			p.Marks = gw
		}
		// Each film's and series' rank on the server, by its value, for
		// title pages and the Rank sort.
		sh.background(func() { p.KeepRanks(ctx, 10*time.Minute) })
		// Identification: TMDB searched as the library's titles are
		// described (TMDB itself); a title fixed by hand is fetched at once.
		p.SearchTMDB = func(ctx context.Context, query string) ([]tmdb.Title, error) {
			src := gw.titleSource()
			if src == nil {
				return nil, tmdb.ErrNotFound
			}
			titles, _, err := src.Search(ctx, query)
			return titles, err
		}
		p.Images = sh.images
		p.OnRetitled = sh.titles.Wake
		// What an app that imports episodes asks: from TMDB itself.
		p.EpisodeOrders = func(ctx context.Context, tmdbID int) (*tmdb.EpisodeOrders, error) {
			c, ok := gw.titleSource().(*tmdb.Client)
			if !ok || c == nil {
				return nil, admin.ErrNoTMDB
			}
			return c.EpisodeOrders(ctx, tmdbID)
		}
		p.ReadSeriesOrders = sh.titles.ReadOrders
		p.ChooseSeriesOrder = sh.titles.ChooseOrder
		// The genres left out are chosen among TMDB's own.
		p.TMDBGenres = func(ctx context.Context, kind string) ([]tmdb.Genre, error) {
			c, ok := gw.titleSource().(*tmdb.Client)
			if !ok || c == nil {
				return nil, admin.ErrNoTMDB
			}
			return c.Genres(ctx, kind)
		}
		// The metadata editor: TMDB's images of a title, from TMDB itself.
		p.TitleImages = func(ctx context.Context, kind string, tmdbID int) (map[string][]tmdb.Image, error) {
			c, ok := gw.titleSource().(*tmdb.Client)
			if !ok || c == nil {
				return nil, admin.ErrNoTMDB
			}
			return c.TitleImages(ctx, kind, tmdbID)
		}
		panel.set(p.Handler())
		// Made by the wizard meanwhile, perhaps: asked again.
		if _, _, havePanelLogin, err = db.PanelAccount(ctx); err != nil {
			return err
		}
		if !havePanelLogin {
			logger.Warn("the control panel has no login yet: make one with overfin-backend -set-panel-password (docker exec -it <backend> /overfin-backend -set-panel-password)")
		}
	}

	for {
		select {
		case err := <-errc:
			return err
		case <-hup:
			if err := gw.reload(os.Getenv); err != nil {
				logger.Error("configuration not reloaded; the running one stays", "err", err)
			} else {
				logger.Info("configuration reloaded")
			}
		case <-ctx.Done():
			return shutdown()
		}
	}
}

// backgroundGrace is how long shutdown waits for the background work to
// end (deploy/compose.yaml's stop_grace_period leaves room for it).
const backgroundGrace = 10 * time.Second

// newShared makes what lives for the whole run.
func newShared(cfg *config.Config, db *store.Store, moduleDBs map[string]*sql.DB, k *keys.Keys, logger *slog.Logger) (*shared, error) {
	art := images.New(64 << 20)
	art.ArtworkDir = filepath.Join(filepath.Dir(cfg.Storage.Path), "artwork")
	sh := &shared{logger: logger, db: db, moduleDBs: moduleDBs, keys: k,
		images: art, tickets: playback.NewTickets(24 * time.Hour),
		searches: &api.AccountLimiter{PerMinute: 30},
		// TMDB asked about titles not kept yet, per account: far above
		// browsing, and a series wished whole fits.
		lookups: &api.AccountLimiter{PerMinute: 120},
		// Emails, with the operator's own templates next to the database.
		emails: &emails.Writer{Dir: filepath.Join(filepath.Dir(cfg.Storage.Path), "mail-templates"), Store: db, Logger: logger},
		proof:  &proof.Checker{Key: k.Proof}}
	// Notices: account events, by email and webhook, as the panel sets.
	sh.notices = &notices.Notifier{Store: db, Emails: sh.emails, Managed: cfg.Identity.Mode == "managed",
		Site: siteURL(cfg), Logger: logger, Mail: func() notices.Sender {
			if s := sh.mail.Load(); s != nil {
				return s
			}
			return nil
		}}
	return sh, nil
}

// runRecovery runs -recover-tokens: what was sealed with a lost secret key
// is forgotten, to be given again.
func runRecovery(cfg *config.Config, db *store.Store, k *keys.Keys, logger *slog.Logger) error {
	return forgetOldKey(context.Background(), logger, db, k.Check)
}

// hsts tells browsers to come back over HTTPS only, for a year: on a site
// served over HTTPS, by its gateway or by a proxy in front (site.url says
// https://). Its other subdomains are the operator's business.
func hsts(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000")
		next.ServeHTTP(w, r)
	})
}

// settingUp is what the site answers until Overfin is set up.
var settingUp = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Retry-After", "30")
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, "This site is being set up. Come back in a moment.", http.StatusServiceUnavailable)
})

// swap serves whichever handler it holds, which can change while serving:
// a notice or the setup page first, then Overfin itself.
type swap struct{ h atomic.Pointer[http.Handler] }

func newSwap(h http.Handler) *swap {
	s := &swap{}
	s.set(h)
	return s
}

func (s *swap) set(h http.Handler) { s.h.Store(&h) }

func (s *swap) ServeHTTP(w http.ResponseWriter, r *http.Request) { (*s.h.Load()).ServeHTTP(w, r) }

// purgeExpired deletes expired sessions and logins every hour. They are
// already refused when expired; this only keeps the database small.
func purgeExpired(ctx context.Context, db *store.Store, logger *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if _, err := db.DeleteExpiredSessions(ctx); err != nil && ctx.Err() == nil {
			logger.Error("purging expired sessions failed", "err", err)
		}
		if _, err := db.DeleteExpiredLogins(ctx); err != nil && ctx.Err() == nil {
			logger.Error("purging expired logins failed", "err", err)
		}
		// Modules that failed to forget a deletion are told again.
		if _, err := db.RetryForgets(ctx); err != nil && ctx.Err() == nil {
			logger.Error("telling modules again of deletions failed", "err", err)
		}
		if err := db.TrimRevokedLogins(ctx); err != nil && ctx.Err() == nil {
			logger.Error("purging old revocations failed", "err", err)
		}
		if err := db.DeleteOldEmailLinks(ctx); err != nil && ctx.Err() == nil {
			logger.Error("purging old links failed", "err", err)
		}
		if err := db.DeleteExpiredDeviceCodes(ctx); err != nil && ctx.Err() == nil {
			logger.Error("purging expired device codes failed", "err", err)
		}
		// The catalog's change log, for paired servers' readings of what
		// changed: 30 days (MSFP catalog section 3.2); one that last read
		// before gets the whole list.
		if err := db.TrimTitleChanges(ctx, time.Now().Add(-30*24*time.Hour)); err != nil && ctx.Err() == nil {
			logger.Error("trimming the catalog's changes failed", "err", err)
		}
		// Downloads' playbacks past their 30 days of late reports (MSFP
		// Media playing 6).
		if err := db.TrimDownloadPlays(ctx, time.Now().Add(-wire.LateReports)); err != nil && ctx.Err() == nil {
			logger.Error("purging downloads past their late reports failed", "err", err)
		}
		// Arrived wishes past a year weigh nothing; frames of episodes gone
		// from the libraries serve nothing.
		if err := db.ForgetArrivals(ctx, time.Now().AddDate(-1, 0, 0)); err != nil && ctx.Err() == nil {
			logger.Error("purging old wish arrivals failed", "err", err)
		}
		if err := db.TrimFrames(ctx, time.Now().Add(-7*24*time.Hour)); err != nil && ctx.Err() == nil {
			logger.Error("purging frames of episodes gone failed", "err", err)
		}
		if err := db.DeleteUnusedUploads(ctx); err != nil && ctx.Err() == nil {
			logger.Error("purging unused artwork uploads failed", "err", err)
		}
		// Those who registered and never confirmed their address go.
		if n, err := db.DeleteUnconfirmed(ctx, time.Now().Add(-api.UnconfirmedFor)); err != nil && ctx.Err() == nil {
			logger.Error("removing unconfirmed registrations failed", "err", err)
		} else if n > 0 {
			logger.Info("unconfirmed registrations removed", "people", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// forgetOldKey ends what the lost secret key sealed and can't be read
// again (PINs and logins, reset; federation, started afresh), then makes
// the current key the database's key.
func forgetOldKey(ctx context.Context, logger *slog.Logger, db *store.Store, check []byte) error {
	pins, logins, peers, err := db.ForgetSealed(ctx)
	if err != nil {
		return err
	}
	if err := db.SetKeyCheck(ctx, check); err != nil {
		return err
	}
	logger.Info("recovery: done; PINs cleared and everyone logs in again; federation starts afresh, under new keys, and peers pair again",
		"pins", pins, "logins", logins, "peers", peers)
	return nil
}

// pocketIDSetup is what Overfin gives Pocket ID: its client and the groups
// the configuration names.
func pocketIDSetup(cfg *config.Config) (*connector.PocketID, connector.Client, []string) {
	cn, o := cfg.Connector, cfg.OIDC
	p := &connector.PocketID{BaseURL: cn.URL, Key: cfg.Secrets.ConnectorToken, HTTP: oidc.NewClient(cn.Dial)}
	client := connector.Client{ID: o.ClientID, Name: "Overfin", Secret: cfg.Secrets.OIDCClientSecret, LaunchURL: siteURL(cfg)}
	if o.RedirectURL != "" {
		client.CallbackURLs = append(client.CallbackURLs, o.RedirectURL)
	}
	var groups []string
	for _, g := range []string{cfg.Admin.Group, cfg.Identity.RequiredGroup} {
		if g != "" && !slices.Contains(groups, g) {
			groups = append(groups, g)
		}
	}
	return p, client, groups
}

// setUpPocketID makes sure Pocket ID has Overfin's client (its ID, secret
// and the site's return address) and the groups
// the configuration names, trying again until Pocket ID answers.
func setUpPocketID(ctx context.Context, cfg *config.Config, logger *slog.Logger) {
	cn := cfg.Connector
	p, client, groups := pocketIDSetup(cfg)
	for wait := 5 * time.Second; ; wait = min(2*wait, 5*time.Minute) {
		err := p.Setup(ctx, client, groups)
		if err == nil {
			logger.Info("Pocket ID is set up for Overfin", "client", client.ID, "groups", groups)
			if email := cn.FirstAdmin; email != "" {
				if made, err := p.FirstAdmin(ctx, email, groups); err != nil {
					logger.Error("making Pocket ID's first admin failed", "err", err)
				} else if made {
					logger.Info("Pocket ID's first admin is made (connector.first_admin); " +
						"Pocket ID's own command, pocket-id one-time-access-token followed by their email, gives them a sign-in link")
				}
			}
			if s, err := p.Signups(ctx); err == nil && s == "disabled" {
				logger.Warn("Pocket ID's sign-ups are disabled, so invitation links can't work: set ALLOW_USER_SIGNUPS=withToken there")
			}
			return
		}
		logger.Warn("setting up Pocket ID failed; trying again", "err", err, "in", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// listenSocket listens on a unix socket at path, for the gateway beside the
// backend: one left by a former run goes first. Only this user and its
// group may connect: in the official images both run as the same user;
// installed natively, the gateway's own user is in the backend's group,
// which nothing else of the backend's is open to (umask 077).
func listenSocket(path string) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o660); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// clearDeliveries removes what deliveries left in the cache when Overfin
// last stopped.
func clearDeliveries(ctx context.Context, e *delivery.Executor, logger *slog.Logger) {
	if err := e.Clear(ctx); err != nil {
		logger.Warn("could not clear the deliveries left from before", "err", err)
	}
}

// cacheRoot is Overfin's cache folder (OVERFIN_CACHE_DIR), else one in the
// temporary folder.
func cacheRoot(getenv func(string) string) string {
	if dir := getenv("OVERFIN_CACHE_DIR"); dir != "" {
		return dir
	}
	return filepath.Join(os.TempDir(), "overfin")
}

// ownFolders are where Overfin keeps its own files, as its settings place
// them: its data, secret key, cache, local socket and pairing, the
// temporary folder, and its configuration file. None is ever a library's
// (files.Own), and the folder chooser leaves them out.
func ownFolders(cfg *config.Config, configPath string, getenv func(string) string) []string {
	paths := []string{filepath.Dir(cfg.Storage.Path), filepath.Dir(config.KeyFile), cacheRoot(getenv), os.TempDir()}
	for _, env := range []string{"OVERFIN_LOCAL_SOCKET", "OVERFIN_PAIRING_FILE"} {
		if path := getenv(env); path != "" {
			paths = append(paths, filepath.Dir(path))
		}
	}
	if configPath != "" {
		paths = append(paths, configPath)
	}
	own := make([]string, 0, len(paths))
	for _, path := range paths {
		if abs, err := filepath.Abs(path); err == nil {
			path = abs
		}
		// Compared with libraries' real paths.
		if real, err := filepath.EvalSymlinks(path); err == nil {
			path = real
		}
		own = append(own, path)
	}
	return own
}

// ffmpegPath is the image's ffmpeg (OVERFIN_FFMPEG), ffprobe beside it;
// "" without one: Overfin then converts, probes and previews nothing.
func ffmpegPath() string { return os.Getenv("OVERFIN_FFMPEG") }

// hardware is where Overfin's ffmpeg converts pictures: the GPU the
// control panel names (hardwareOf).
func hardware(db *store.Store) func(ctx context.Context) delivery.Hardware {
	return func(ctx context.Context) delivery.Hardware {
		family, device, err := db.Transcoding(ctx)
		if err != nil {
			return delivery.Hardware{}
		}
		f, _ := gpu.Find(family)
		return hardwareOf(f, device)
	}
}

// hardwareOf is where Overfin's ffmpeg converts pictures on family f, at
// its render device for Intel and AMD: an NVIDIA GPU by CUDA, an Intel or
// AMD one by VA-API, else the processor.
func hardwareOf(f gpu.Family, device string) delivery.Hardware {
	var hw delivery.Hardware
	switch {
	case f.Mode == "nvenc":
		hw = delivery.Hardware{API: delivery.CUDA}
	case (f.Mode == "qsv" || f.Mode == "vaapi") && strings.HasPrefix(device, "/dev/dri/renderD"):
		hw = delivery.Hardware{API: delivery.VAAPI, Render: device, ToneMaps: f.Vendor == "Intel"}
	default:
		return delivery.Hardware{}
	}
	tokens := map[gpu.Codec]string{gpu.H264: "h264", gpu.HEVC: "hevc", gpu.HEVC10: "hevc10", gpu.VP9: "vp9", gpu.VP910: "vp910",
		gpu.AV1: "av1", gpu.MPEG2: "mpeg2video", gpu.VC1: "vc1"}
	for _, c := range f.Decodes {
		if t := tokens[c]; t != "" && !slices.Contains(hw.Decodes, t) {
			hw.Decodes = append(hw.Decodes, t)
		}
	}
	for _, c := range f.Encodes {
		if t := tokens[c]; (t == "h264" || t == "hevc" || t == "av1") && !slices.Contains(hw.Encodes, t) {
			hw.Encodes = append(hw.Encodes, t)
		}
	}
	if len(hw.Encodes) == 0 {
		// A GPU with no encoder (AMD's Navi 24): the processor converts.
		return delivery.Hardware{}
	}
	return hw
}
