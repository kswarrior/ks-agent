package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"ks-agent/internal/agentrunner"
	"ks-agent/internal/android"
	"ks-agent/internal/backup"
	"ks-agent/internal/config"
	"ks-agent/internal/extensions"
	"ks-agent/internal/httpapi"
	"ks-agent/internal/knowledge"
	"ks-agent/internal/lsp"
	"ks-agent/internal/mcp"
	"ks-agent/internal/preview"
	"ks-agent/internal/skills"
	"ks-agent/internal/store"
	"ks-agent/internal/terminal"
)

const version = "0.3.0"

// defaultPort is used by `ks-agent launch` when neither --port nor PORT is
// given.
const defaultPort = "8080"

// pidFileName is written by `ks-agent launch --daemon` and read by
// `ks-agent stop` so the CLI can find the running server.
const pidFileName = "ks-agent.pid"

func main() {
	args := os.Args[1:]
	command := "launch"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command = args[0]
		args = args[1:]
	}
	var err error
	switch command {
	case "launch":
		err = cmdLaunch(args)
	case "stop":
		err = cmdStop(args)
	case "status":
		err = cmdStatus(args)
	case "version", "--version", "-v":
		fmt.Printf("ks-agent %s\n", version)
	case "help", "--help", "-h":
		printHelp()
	default:
		fmt.Fprintf(os.Stderr, "ks-agent: unknown command %q\n\n", command)
		printHelp()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "ks-agent: %v\n", err)
		os.Exit(1)
	}
}

func printHelp() {
	fmt.Print(`ks-agent ` + version + ` — self-hosted AI agent panel

Usage:
  ./ks-agent [launch] [--port 8080] [--daemon] [--log-file PATH]
  ./ks-agent stop [--port 8080]
  ./ks-agent status [--port 8080]
  ./ks-agent help
  ./ks-agent version

Commands:
  launch    Start the KS Agent server (default command).
            --port, -p   Port to listen on (default 8080, or PORT env).
            --daemon     Run in the background; prints the PID and logs to
                         <data-dir>/ks-agent.log (or --log-file).
            --log-file   Daemon log location.
  stop      Stop the running server (uses the pid file written by launch
            --daemon, or the process listening on the port).
  status    Report whether the server on the port is running.

Environment:
  PORT                        Default listen port (8080).
  KS_ROOT_DIR, KS_DATA_DIR    State locations (database, config, browser).
  KS_ENGINE_BIN               Path to the ks-engine binary.
  KS_LOGIN_PASSWORD           Optional UI login password (see Settings).
`)
}

// parseLaunchFlags consumes launch arguments without disturbing the normal
// env-based configuration.
func parseLaunchFlags(args []string) (port string, daemon bool, logFile string, err error) {
	port = strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = defaultPort
	}
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; arg {
		case "--port", "-p":
			if i+1 >= len(args) {
				return "", false, "", fmt.Errorf("%s requires a port number", arg)
			}
			i++
			port = strings.TrimSpace(args[i])
		case "--daemon", "-d":
			daemon = true
		case "--log-file":
			if i+1 >= len(args) {
				return "", false, "", errors.New("--log-file requires a path")
			}
			i++
			logFile = strings.TrimSpace(args[i])
		default:
			return "", false, "", fmt.Errorf("unknown launch option %q (see ./ks-agent help)", arg)
		}
	}
	if n, convErr := strconv.Atoi(port); convErr != nil || n < 1 || n > 65535 {
		return "", false, "", fmt.Errorf("invalid port %q", port)
	}
	return port, daemon, logFile, nil
}

func cmdLaunch(args []string) error {
	port, daemon, logFile, err := parseLaunchFlags(args)
	if err != nil {
		return err
	}
	if daemon {
		return daemonize(port, logFile)
	}
	os.Setenv("PORT", port)
	return runServer()
}

// daemonize re-executes this binary in the background with the requested
// port, writing a pid file so `ks-agent stop` can find it.
func daemonize(port, logFile string) error {
	if err := os.Setenv("PORT", port); err != nil {
		return err
	}
	if running, pid := serverRunning(port); running {
		return fmt.Errorf("ks-agent is already running on port %s (pid %d); stop it first or choose another port", port, pid)
	}
	cfg := config.FromEnv()
	if err := cfg.EnsureDirs(); err != nil {
		return err
	}
	if logFile == "" {
		logFile = filepath.Join(cfg.DefaultDBDir(), "ks-agent.log")
	}
	f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	defer f.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	proc := exec.Command(exe, "launch", "--port", port)
	proc.Stdout = f
	proc.Stderr = f
	proc.Env = os.Environ()
	if err := proc.Start(); err != nil {
		return fmt.Errorf("start daemon: %w", err)
	}
	// Wait briefly for the server to come up so failures surface.
	deadline := time.Now().Add(15 * time.Second)
	up := false
	for time.Now().Before(deadline) {
		if running, _ := serverRunning(port); running {
			up = true
			break
		}
		if proc.ProcessState != nil && proc.ProcessState.Exited() {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !up {
		return errors.New("server did not become healthy within 15s; see " + logFile)
	}
	pidDir := pidFileDir()
	_ = os.MkdirAll(pidDir, 0o755)
	pidPath := filepath.Join(pidDir, pidFileName)
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(proc.Process.Pid)+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Printf("ks-agent started on port %s (pid %d)\nlog: %s\npid file: %s\n", port, proc.Process.Pid, logFile, pidPath)
	return nil
}

func cmdStop(args []string) error {
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = defaultPort
	}
	for i := 0; i < len(args); i++ {
		if (args[i] == "--port" || args[i] == "-p") && i+1 < len(args) {
			i++
			port = strings.TrimSpace(args[i])
		}
	}
	running, pid := serverRunning(port)
	if !running {
		removePidFile()
		fmt.Printf("ks-agent is not running on port %s\n", port)
		return nil
	}
	// Prefer the pid file (exact daemon child); fall back to the port owner.
	target := pid
	if data, err := os.ReadFile(filepath.Join(pidFileDir(), pidFileName)); err == nil {
		if filePID, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && filePID > 0 {
			if procAlive(filePID) {
				target = filePID
			}
		}
	}
	proc, err := os.FindProcess(target)
	if err != nil {
		return fmt.Errorf("find process %d: %w", target, err)
	}
	if err := proc.Signal(syscall.SIGTERM); err != nil {
		return fmt.Errorf("signal process %d: %w", target, err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if !procAlive(target) {
			removePidFile()
			fmt.Printf("ks-agent stopped (pid %d)\n", target)
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err := proc.Kill(); err != nil {
		return fmt.Errorf("force kill %d: %w", target, err)
	}
	removePidFile()
	fmt.Printf("ks-agent force-stopped (pid %d)\n", target)
	return nil
}

func cmdStatus(args []string) error {
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = defaultPort
	}
	for i := 0; i < len(args); i++ {
		if (args[i] == "--port" || args[i] == "-p") && i+1 < len(args) {
			i++
			port = strings.TrimSpace(args[i])
		}
	}
	running, pid := serverRunning(port)
	if running {
		fmt.Printf("ks-agent is running on port %s (pid %d)\n", port, pid)
		return nil
	}
	fmt.Printf("ks-agent is not running on port %s\n", port)
	return nil
}

func pidFileDir() string {
	cfg := config.FromEnv()
	return cfg.DefaultDBDir()
}

func removePidFile() {
	_ = os.Remove(filepath.Join(pidFileDir(), pidFileName))
}

// serverRunning reports whether something serves /api/health on the port and
// returns the listener pid when discoverable via /proc.
func serverRunning(port string) (bool, int) {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/api/health")
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == 200 {
			return true, portListenerPID(port)
		}
		return false, 0
	}
	return false, 0
}

func portListenerPID(port string) int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0
	}
	inodes := map[string]bool{}
	for _, entry := range entries {
		dir := filepath.Join("/proc", entry.Name(), "fd")
		fds, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join(dir, fd.Name()))
			if err != nil {
				continue
			}
			if strings.HasPrefix(link, "socket:[") {
				inodes[strings.TrimSuffix(strings.TrimPrefix(link, "socket:["), "]")] = true
			}
		}
	}
	wantPort, convErr := strconv.Atoi(port)
	if convErr != nil {
		return 0
	}
	// The listener may bind v4 or v6; /proc/net/tcp{,6} use hex ports.
	for _, table := range []string{"tcp", "tcp6"} {
		entries64, dirErr := os.ReadDir("/proc")
		if dirErr != nil {
			break
		}
		_ = entries64
		for _, entry := range entries {
			data, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "net", table))
			if err != nil {
				continue
			}
			for _, line := range strings.Split(string(data), "\n") {
				fields := strings.Fields(line)
				if len(fields) < 10 {
					continue
				}
				local := fields[1]
				hexPort := local[strings.LastIndex(local, ":")+1:]
				n, parseErr := strconv.ParseInt(hexPort, 16, 32)
				if parseErr != nil || int(n) != wantPort || fields[3] != "0A" {
					continue
				}
				if inodes[fields[9]] {
					if pid, pidErr := strconv.Atoi(entry.Name()); pidErr == nil {
						return pid
					}
				}
			}
		}
	}
	return 0
}

func procAlive(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	return err == nil
}

// runServer starts the KS Agent server in the foreground.
func runServer() error {
	cfg := config.FromEnv()
	if err := cfg.EnsureDirs(); err != nil {
		return err
	}
	st, err := store.New(cfg)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer st.Close()

	ensureChats(st)

	sk := skills.New(cfg)
	mc := mcp.New(cfg)
	go mc.Ready("")
	ls := lsp.New(cfg)
	pv := preview.New(cfg)
	and := android.New(cfg)
	bk := &backup.Service{Store: st}
	kn := knowledge.New(st)
	ext := extensions.New(cfg)
	run := agentrunner.New(cfg, st, sk, mc, ls, pv, and, kn, ext)
	term := terminal.New()

	handler := httpapi.New(cfg, st, sk, mc, ls, pv, and, bk, kn, run, term, ext)
	server := &http.Server{
		Addr:              cfg.Addr(),
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ln, err := net.Listen("tcp", cfg.Addr())
	if err != nil {
		return err
	}
	go func() {
		log.Printf("ks-agent listening on http://%s (root %s, workspace %s)", cfg.Addr(), cfg.Root, cfg.Workspace)
		if serveErr := server.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			log.Fatalf("ks-agent: %v", serveErr)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = server.Shutdown(shutdownCtx)
	term.CloseAll()
	run.Close()
	ext.StopAll()
	and.Close()
	log.Print("ks-agent stopped")
	return nil
}

func ensureChats(st *store.Store) {
	projects, err := st.ListProjects()
	if err != nil {
		return
	}
	for _, project := range projects {
		chats, err := st.ListChats(project.ID)
		if err == nil && len(chats) == 0 {
			_, _ = st.CreateChat(project.ID, "New chat", nil)
		}
	}
}
