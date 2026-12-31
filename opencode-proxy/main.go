package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

func main() {
	defaultHost := envOrDefault("OPENCODE_PROXY_HOST", "127.0.0.1")
	defaultBin := envOrDefault("OPENCODE_BIN", "opencode")

	host := flag.String("host", defaultHost, "listen host")
	port := flag.Int("port", envIntOrDefault("OPENCODE_PROXY_PORT", 6060), "listen port")
	opencodeBin := flag.String("opencode", defaultBin, "path to the OpenCode CLI")
	timeout := flag.Duration("timeout", defaultTimeout, "maximum time for one OpenCode request")
	flag.Parse()

	oc, err := NewOpenCode(*opencodeBin, *timeout)
	if err != nil {
		log.Fatalf("opencode-proxy: %v", err)
	}
	defer oc.Close()

	server := NewServer(oc)
	httpServer := &http.Server{
		Addr:              net.JoinHostPort(*host, strconv.Itoa(*port)),
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	listener, err := net.Listen("tcp", httpServer.Addr)
	if err != nil {
		log.Fatalf("opencode-proxy: listen on %s: %v", httpServer.Addr, err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
	}()

	log.Printf("opencode-proxy listening on http://%s", listener.Addr())
	log.Printf("OpenAI-compatible base URL: http://%s/v1", listener.Addr())
	log.Printf("models: GET /v1/models; chat: POST /v1/chat/completions; health: GET /health")
	if err := httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("opencode-proxy: %v", err)
	}
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envIntOrDefault(key string, fallback int) int {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}
