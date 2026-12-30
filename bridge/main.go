// Command bridge holds Claude Code hook requests open until they are answered
// from a Garmin Edge or by voice from a phone.
package main

import (
	"log"
	"net/http"
	"os"
	"time"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	token := os.Getenv("EDGE_TOKEN")
	if len(token) < 32 {
		log.Fatal("EDGE_TOKEN em falta ou curto (usa: openssl rand -hex 32)")
	}
	hold, err := time.ParseDuration(env("EDGE_HOLD", "4m"))
	if err != nil {
		log.Fatalf("EDGE_HOLD: %v", err)
	}
	b := NewBridge(token, hold, 45*time.Second)
	if ht := os.Getenv("HOOK_TOKEN"); ht != "" {
		if len(ht) < 32 || ht == token {
			log.Fatal("HOOK_TOKEN curto ou igual ao EDGE_TOKEN (usa: openssl rand -hex 32)")
		}
		b.hookToken = ht
	}

	// Two listeners on purpose: only the device one goes behind the tunnel.
	hookAddr := env("EDGE_HOOK_ADDR", "127.0.0.1:8790")
	devAddr := env("EDGE_DEVICE_ADDR", "127.0.0.1:8791")
	errc := make(chan error, 2)
	serve := func(addr string, h http.Handler) {
		s := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second}
		errc <- s.ListenAndServe()
	}
	go serve(hookAddr, b.HookHandler())
	go serve(devAddr, b.DeviceHandler())
	log.Printf("hooks em %s (local), dispositivo em %s (atrás do túnel)", hookAddr, devAddr)
	log.Fatal(<-errc)
}
