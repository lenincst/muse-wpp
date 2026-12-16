// Comando do relay. Configuração por variáveis de ambiente:
//
//	LISTEN       endereço (padrão 127.0.0.1:8787)
//	BASE_PATH    prefixo das rotas (padrão /muse-wpp)
//	DATA_FILE    arquivo de cadastro dos aparelhos (padrão ./data/devices.json)
//	TRUST_PROXY  "1" quando estiver atrás do nginx
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/lecodaro/muse-wpp/relay"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	store, err := relay.OpenStore(env("DATA_FILE", "./data/devices.json"))
	if err != nil {
		log.Error("abrir cadastro", "err", err)
		os.Exit(1)
	}
	r := relay.New(relay.Config{BasePath: env("BASE_PATH", "/muse-wpp"), TrustProxy: os.Getenv("TRUST_PROXY") == "1"}, store, log)
	srv := &http.Server{Addr: env("LISTEN", "127.0.0.1:8787"), Handler: r.Handler(), ReadHeaderTimeout: 15 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	log.Info("relay no ar", "addr", srv.Addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Error("servidor", "err", err)
		os.Exit(1)
	}
}
