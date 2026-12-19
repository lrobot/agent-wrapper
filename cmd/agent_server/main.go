package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/lrobot/cld/internal/gateway"
)

var version = "dev"

func main() {
	host := flag.String("host", "127.0.0.1", "listen address")
	port := flag.Int("port", 8787, "listen port")
	token := flag.String("token", os.Getenv("AGENT_SERVER_TOKEN"), "optional access token (env: AGENT_SERVER_TOKEN)")
	proxy := flag.String("proxy", "", "default outbound proxy URL (e.g. http://127.0.0.1:7890 or socks5://...)")
	corsOrigin := flag.String("cors-origin", "*", "CORS Access-Control-Allow-Origin value")
	noReload := flag.Bool("no-reload", false, "disable POST /api/reload")
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("agent_server %s\n", version)
		return
	}

	addr := net.JoinHostPort(*host, strconv.Itoa(*port))
	if !isLoopbackHost(*host) && strings.TrimSpace(*token) == "" {
		log.Printf("WARNING: listening on non-loopback address %s without --token; anyone on the network can call your instances", addr)
	}

	srv := gateway.NewServer(gateway.Config{
		Version:       version,
		GlobalProxy:   strings.TrimSpace(*proxy),
		AccessToken:   strings.TrimSpace(*token),
		CORSOrigin:    strings.TrimSpace(*corsOrigin),
		DisableReload: *noReload,
		StaticHandler: spaHandler(),
	})

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           srv,
		ReadHeaderTimeout: 15 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("agent_server %s listening on http://%s (instances: %d)", version, addr, srv.InstanceCount())
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("agent_server: %v", err)
		}
	}()

	<-ctx.Done()
	log.Printf("agent_server: shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.Printf("agent_server: shutdown error: %v", err)
	}
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}
