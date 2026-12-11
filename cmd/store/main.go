package main

import (
	"log"

	"vyshbuild/internal/api"
	"vyshbuild/internal/store"
)

func main() {
	handler, err := store.NewHandler(api.Env("DATA_DIR", "./data"))
	if err != nil {
		log.Fatal(err)
	}
	log.Fatal(api.Serve("store", handler))
}
