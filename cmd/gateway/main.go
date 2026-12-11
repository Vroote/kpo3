package main

import (
	"log"
	"net/http"
	"time"

	"vyshbuild/internal/api"
	"vyshbuild/internal/gateway"
)

func main() {
	storeURL := api.Env("STORE_URL", "http://store:8080")
	analyzeURL := api.Env("ANALYZE_URL", "http://analyze:8080")
	client := &http.Client{Timeout: 8 * time.Second}
	log.Fatal(api.Serve("gateway", gateway.NewHandler(storeURL, analyzeURL, client)))
}
