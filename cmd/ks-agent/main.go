package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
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

func main() {
	cfg := config.FromEnv()
	if err := cfg.EnsureDirs(); err != nil {
		log.Fatalf("ks-agent: %v", err)
	}
	st, err := store.New(cfg)
	if err != nil {
		log.Fatalf("ks-agent: open database: %v", err)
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

	go func() {
		log.Printf("ks-agent listening on http://%s (root %s, workspace %s)", cfg.Addr(), cfg.Root, cfg.Workspace)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("ks-agent: %v", err)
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
