package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"time"
)

type Error struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	ArtifactID string `json:"artifact_id,omitempty"`
}

type ErrorResponse struct {
	Error Error `json:"error"`
}

func JSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(status)
	if err := json.NewEncoder(writer).Encode(value); err != nil {
		log.Printf("write JSON response: %v", err)
	}
}

func WriteError(writer http.ResponseWriter, status int, code, message, artifactID string) {
	JSON(writer, status, ErrorResponse{Error{Code: code, Message: message, ArtifactID: artifactID}})
}

func DecodeJSON(body io.Reader, target any) error {
	decoder := json.NewDecoder(body)
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra json.RawMessage
	err := decoder.Decode(&extra)
	if errors.Is(err, io.EOF) {
		return nil
	}
	if err == nil {
		return errors.New("expected exactly one JSON value")
	}
	return err
}

func NewMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(writer http.ResponseWriter, _ *http.Request) {
		JSON(writer, http.StatusOK, map[string]string{"status": "ok"})
	})
	return mux
}

func Env(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func Serve(service string, handler http.Handler) error {
	address := Env("ADDR", ":8080")
	server := &http.Server{
		Addr:              address,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       20 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	log.Printf("%s listening on %s", service, address)
	return fmt.Errorf("%s: %w", service, server.ListenAndServe())
}
