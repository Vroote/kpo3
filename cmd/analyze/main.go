package main

import (
	"log"
	"net/http"
	"time"

	"vyshbuild/internal/analyze"
	"vyshbuild/internal/api"
)

func main() {
	directory := api.Env("DATA_DIR", "./data")
	storeURL := api.Env("STORE_URL", "http://store:8080")
	client := &http.Client{Timeout: 4 * time.Second}
	handler, err := analyze.NewHandler(directory, storeURL, client)
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(api.Serve("analyze", handler))
}
