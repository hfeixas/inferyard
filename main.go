// Inferyard gives every AI client one address for whatever models your machines are running.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/hfeixas/inferyard/internal/agent"
	"github.com/hfeixas/inferyard/internal/detect"
	"github.com/hfeixas/inferyard/internal/gateway"
	"github.com/hfeixas/inferyard/internal/trust"
)

// version is set by scripts/build.sh. "go install" doesn't, and the module's own version is used.
var version string

func init() {
	if version != "" {
		return
	}
	version = "dev"
	if b, ok := debug.ReadBuildInfo(); ok && strings.HasPrefix(b.Main.Version, "v") && !strings.Contains(b.Main.Version, "-") {
		version = b.Main.Version[1:]
	}
}

const usage = `Inferyard: one address for every model your machines are running.

  inferyard gateway [--listen 127.0.0.1:4141] [--data DIR] [--cert FILE --cert-key FILE]
      The address your tools connect to, and its web page.

  inferyard open
      On the gateway's machine: opens its web page, signed in.

  inferyard agent --gateway URL --token-file FILE [--name NAME] [--server-key PORT=FILE]... [--manage] [--services FILE]
      Finds models and offers them to the gateway. --manage lets admins install and run marketplace builds here.
      --services FILE allows control of only the user services registered in a local JSON file.

  inferyard scan [--server-key PORT=FILE]...
      Shows which model servers are running on this machine, and changes nothing.

  inferyard install gateway|agent [the same options]
      Runs it in the background, now and whenever the machine starts. "uninstall" undoes it.
      "install --print" shows the service file and changes nothing.

  inferyard version
`

// fewCores is as many as passing words on can use. Spread over all the cores of a large machine, Go spends more time
// handing the work around than doing it, and those cores are the model's.
func fewCores() {
	if os.Getenv("GOMAXPROCS") == "" {
		runtime.GOMAXPROCS(min(runtime.NumCPU(), 4))
	}
}

func main() {
	fewCores()
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	if kind := os.Args[1]; (kind == "gateway" || kind == "agent") && os.Getenv(keeping) != "" {
		os.Unsetenv(keeping)
		if err := keep(ctx, os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, "inferyard:", err)
			os.Exit(1)
		}
		return
	}
	ctx, end := underKeeper(ctx)
	switch os.Args[1] {
	case "gateway":
		err = runGateway(ctx, os.Args[2:], end)
	case "open":
		err = openPage(os.Args[2:])
	case "agent":
		err = runAgent(ctx, os.Args[2:], end)
	case "scan":
		err = runScan(ctx, os.Args[2:])
	case "install":
		err = install(ctx, os.Args[2:])
	case "uninstall":
		err = uninstall(ctx, os.Args[2:])
	case "version", "--version", "-v":
		fmt.Println("inferyard", version)
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "inferyard:", err)
		os.Exit(1)
	}
}

func envOr(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

func envInt(name string, fallback int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name))); err == nil && n > 0 {
		return n
	}
	return fallback
}

func dataDir(kind string) string {
	if d := os.Getenv("INFERYARD_DATA"); d != "" {
		return filepath.Join(d, kind)
	}
	base, err := os.UserHomeDir()
	if err != nil {
		base = "."
	}
	return filepath.Join(base, ".inferyard", kind)
}

type gatewayFlags struct {
	listen, dir, cert, key                          string
	publicURL, oidcIssuer, oidcClientID, oidcSecret string
	oidcRole                                        string
	oidcSessionHours                                int
}

func parseGateway(args []string) gatewayFlags {
	var o gatewayFlags
	f := flag.NewFlagSet("gateway", flag.ExitOnError)
	f.StringVar(&o.listen, "listen", "127.0.0.1:4141", "address to listen on; use 0.0.0.0:4141 for other machines to reach it")
	f.StringVar(&o.dir, "data", dataDir("gateway"), "where its settings are kept")
	f.StringVar(&o.cert, "cert", "", "a certificate for https, in PEM; other machines must then use https")
	f.StringVar(&o.key, "cert-key", "", "the certificate's key, in PEM")
	f.StringVar(&o.publicURL, "public-url", envOr("INFERYARD_PUBLIC_URL", ""), "the gateway's public https address, for Microsoft sign-in (e.g. https://inferyard.example.com)")
	f.StringVar(&o.oidcIssuer, "oidc-issuer", envOr("INFERYARD_OIDC_ISSUER", ""), "Microsoft Entra ID issuer URL, e.g. https://login.microsoftonline.com/TENANT/v2.0")
	f.StringVar(&o.oidcClientID, "oidc-client-id", envOr("INFERYARD_OIDC_CLIENT_ID", ""), "Microsoft Entra app client ID for sign-in")
	f.StringVar(&o.oidcSecret, "oidc-client-secret-file", envOr("INFERYARD_OIDC_CLIENT_SECRET_FILE", ""), "file holding the Microsoft Entra client secret")
	f.StringVar(&o.oidcRole, "oidc-role", envOr("INFERYARD_OIDC_ROLE", gateway.DefaultOIDCRole), "the app role a Microsoft account needs to sign in")
	f.IntVar(&o.oidcSessionHours, "oidc-session-hours", envInt("INFERYARD_OIDC_SESSION_HOURS", int(gateway.DefaultOIDCSession/time.Hour)), "how many hours a Microsoft sign-in lasts")
	f.Parse(args)
	return o
}

func (o gatewayFlags) oidcConfig() (gateway.OIDCConfig, error) {
	set := 0
	for _, v := range []string{o.oidcIssuer, o.oidcClientID, o.oidcSecret} {
		if strings.TrimSpace(v) != "" {
			set++
		}
	}
	if set == 0 {
		return gateway.OIDCConfig{}, nil
	}
	if set != 3 {
		return gateway.OIDCConfig{}, errors.New("Microsoft sign-in needs --oidc-issuer, --oidc-client-id and --oidc-client-secret-file together")
	}
	if strings.TrimSpace(o.publicURL) == "" {
		return gateway.OIDCConfig{}, errors.New("Microsoft sign-in needs --public-url, such as https://inferyard.example.com")
	}
	secret, err := readKey(o.oidcSecret)
	if err != nil {
		return gateway.OIDCConfig{}, fmt.Errorf("Microsoft sign-in: %w", err)
	}
	if o.oidcSessionHours < 1 || o.oidcSessionHours > 24*30 {
		return gateway.OIDCConfig{}, errors.New("--oidc-session-hours must be between 1 and 720")
	}
	return gateway.OIDCConfig{Issuer: o.oidcIssuer, ClientID: o.oidcClientID, ClientSecret: secret, PublicURL: o.publicURL,
		Role: o.oidcRole, SessionFor: time.Duration(o.oidcSessionHours) * time.Hour}, nil
}

func shown(fresh *gateway.Fresh) string {
	if fresh == nil {
		return ""
	}
	return fmt.Sprintf("\n  Admin key:  %s\n  Join key:   %s\n\nThese are shown once. The admin key signs you in; machines join with the join key.\n\n", fresh.Admin, fresh.Join)
}

// firstStart makes a new gateway's keys, so that installing it shows them here and not only in a log.
func firstStart(args []string) (string, error) {
	o := parseGateway(args)
	if _, err := o.oidcConfig(); err != nil {
		return "", err
	}
	_, fresh, err := gateway.New(o.dir, version, slog.New(slog.DiscardHandler))
	return shown(fresh), err
}

func runGateway(ctx context.Context, args []string, end ending) error {
	o := parseGateway(args)
	oidc, err := o.oidcConfig()
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	g, fresh, err := gateway.NewWithOIDC(o.dir, version, log, oidc)
	if err != nil {
		return err
	}
	g.Finish, g.Left = end.within, end.left
	var l net.Listener
	if end.port != nil {
		l, err = net.FileListener(end.port)
		end.port.Close()
	} else {
		l, err = net.Listen("tcp", o.listen)
	}
	if err != nil {
		return err
	}
	at := l.Addr().String()
	if host, port, _ := net.SplitHostPort(at); host == "::" || host == "0.0.0.0" {
		at = "127.0.0.1:" + port
	}
	fmt.Printf("Inferyard is at http://%s\n%s", at, shown(fresh))
	if err := gateway.SaveAddress(o.dir, at); err != nil {
		log.Warn("inferyard open won't find this gateway", "err", err)
	}
	var own *gateway.Files
	if o.cert != "" || o.key != "" {
		own = &gateway.Files{Cert: o.cert, Key: o.key}
	}
	return g.Serve(ctx, l, own)
}

// handed is the port that systemd holds for this program, and goes on holding while another takes its place; nil when it
// doesn't.
func systemdSocket() *os.File {
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" {
		return nil
	}
	return os.NewFile(3, "socket")
}

// openPage opens the web page in this machine's browser, signed in, and prints the link for a machine without one.
func openPage(args []string) error {
	o := parseGateway(args)
	at, err := gateway.Address(o.dir)
	if err != nil {
		return fmt.Errorf("no gateway has run here with its settings in %s", o.dir)
	}
	c := http.Client{Timeout: 3 * time.Second}
	res, err := c.Get("http://" + at + "/health")
	if err != nil {
		return fmt.Errorf("the gateway isn't running at http://%s", at)
	}
	res.Body.Close()
	code, err := gateway.NewLink(o.dir)
	if err != nil {
		return err
	}
	link := "http://" + at + "/#/open/" + code
	opener := map[string]string{"darwin": "open", "linux": "xdg-open"}[runtime.GOOS]
	if exec.Command(opener, link).Run() == nil {
		fmt.Println("Opened http://" + at)
		return nil
	}
	fmt.Printf("Open this within a minute. It signs one browser in, once:\n\n  %s\n", link)
	return nil
}

// keyFiles are --server-key flags: a port, and the file that holds the key its server wants.
type keyFiles map[int]string

func (k keyFiles) String() string { return "" }
func (k keyFiles) Set(v string) error {
	port, path, ok := strings.Cut(v, "=")
	n, err := strconv.Atoi(port)
	if !ok || err != nil {
		return errors.New("write it as PORT=FILE")
	}
	key, err := readKey(path)
	k[n] = key
	return err
}

func readKey(path string) (string, error) {
	if rest, home := strings.CutPrefix(path, "~/"); home {
		dir, _ := os.UserHomeDir()
		path = filepath.Join(dir, rest)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(string(data))
	if key == "" {
		return "", fmt.Errorf("%s is empty", path)
	}
	return key, nil
}

func runAgent(ctx context.Context, args []string, end ending) error {
	o, dir, err := agentOptions(args)
	if err != nil {
		return err
	}
	if o.ID, err = keptIn(dir, "id", 8); err != nil {
		return err
	}
	if o.Secret, err = keptIn(dir, "secret", 32); err != nil {
		return err
	}
	o.Finish, o.Left = end.within, end.left
	return agent.New(o).Run(ctx)
}

// agentOptions reads the agent's flags and the key files they name.
func agentOptions(args []string) (o agent.Options, dataDirectory string, err error) {
	f := flag.NewFlagSet("agent", flag.ExitOnError)
	to := f.String("gateway", os.Getenv("INFERYARD_GATEWAY"), "the gateway's address")
	tokenFile := f.String("token-file", "", "file holding the gateway's join key (or set INFERYARD_JOIN)")
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	name := f.String("name", host, "what this machine is called")
	dir := f.String("data", dataDir("agent"), "where it keeps its identity")
	plain := f.Bool("plain", false, "speak plain HTTP to the gateway, without checking who it is; only for a proxy on a network you trust")
	debug := f.Bool("debug", false, "say more")
	manage := f.Bool("manage", false, "allow the gateway administrator to install and run marketplace engines and models")
	services := f.String("services", "", "absolute path to a local JSON list of controllable model services")
	keys := keyFiles{}
	f.Var(keys, "server-key", "PORT=FILE: the key a server here wants; repeat for more")
	f.Parse(args)
	u, err := url.Parse(*to)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return o, "", errors.New("--gateway needs the gateway's address, such as http://10.0.0.5:4141")
	}
	token := os.Getenv("INFERYARD_JOIN")
	if *tokenFile != "" {
		if token, err = readKey(*tokenFile); err != nil {
			return o, "", err
		}
	}
	if token == "" {
		return o, "", errors.New("--token-file needs the file with the gateway's join key")
	}
	if _, _, err := trust.Split(token); err != nil && !*plain {
		return o, "", err
	}
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	skip := map[int]bool{}
	if port, err := strconv.Atoi(u.Port()); err == nil {
		skip[port] = true
	}
	if *manage {
		if *plain {
			return o, "", errors.New("--manage requires a verified gateway; remove --plain and use the complete join key")
		}
		o.MarketDir, err = filepath.Abs(filepath.Join(*dir, "market"))
		if err != nil {
			return o, "", err
		}
	}
	o = agent.Options{Gateway: u, Token: token, Plain: *plain, Name: *name, Version: version, Keys: keys, Skip: skip,
		MarketDir: o.MarketDir, Log: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))}
	if *services != "" {
		if err := o.RegisterServices(*services, *dir); err != nil {
			return o, "", err
		}
	}
	return o, *dir, nil
}

// keptIn is something of this machine's own, made once: its id, so that its name can change, and the secret its keys are
// made from.
func keptIn(dir, name string, size int) (string, error) {
	path := filepath.Join(dir, name)
	if data, err := os.ReadFile(path); err == nil && len(strings.TrimSpace(string(data))) > 0 {
		return strings.TrimSpace(string(data)), nil
	}
	b := make([]byte, size)
	rand.Read(b)
	id := hex.EncodeToString(b)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return id, os.WriteFile(path, []byte(id+"\n"), 0o600)
}

func runScan(ctx context.Context, args []string) error {
	f := flag.NewFlagSet("scan", flag.ExitOnError)
	keys := keyFiles{}
	f.Var(keys, "server-key", "PORT=FILE: the key a server here wants; repeat for more")
	f.Parse(args)
	found, err := new(detect.Finder).Find(ctx, detect.Options{Keys: keys})
	if err != nil {
		return err
	}
	if len(found) == 0 {
		fmt.Println("No model servers are running here.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 3, ' ', 0)
	fmt.Fprintln(w, "PORT\tENGINE\tSTATE\tSLOTS\tMODELS")
	for _, s := range found {
		state, slots, models := string(s.State), "-", make([]string, 0, 3)
		if s.Front != 0 {
			state = fmt.Sprintf("in front of :%d", s.Front)
		} else if s.Cloud {
			state = "a cloud's"
		}
		if s.Load != nil && s.Load.Slots > 0 {
			slots = fmt.Sprintf("%d of %d", s.Load.Running, s.Load.Slots)
		}
		for i, m := range s.Models {
			if i == 3 {
				models = append(models, fmt.Sprintf("and %d more", len(s.Models)-3))
				break
			}
			models = append(models, m.ID)
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\n", s.Port, strings.TrimSpace(detect.EngineName(s.Engine)+" "+s.Version), state, slots, strings.Join(models, ", "))
	}
	return w.Flush()
}
