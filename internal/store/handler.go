package store

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"vyshbuild/internal/api"
	"vyshbuild/internal/files"
)

type handler struct {
	directory string
}

func NewHandler(directory string) (http.Handler, error) {
	if err := os.MkdirAll(directory, 0o750); err != nil {
		return nil, fmt.Errorf("create artifact directory: %w", err)
	}
	service := handler{directory: directory}
	mux := api.NewMux()
	mux.HandleFunc("POST /artifacts", service.create)
	mux.HandleFunc("GET /artifacts/{artifact_id}", service.get)
	mux.HandleFunc("GET /submissions/{submission_id}", service.getSubmission)
	mux.HandleFunc("GET /assignments/{assignment_id}/submissions", service.listSubmissions)
	mux.HandleFunc("PUT /submissions/{submission_id}/report", service.putReport)
	return mux, nil
}

func (service handler) create(writer http.ResponseWriter, request *http.Request) {
	if request.ContentLength > api.MaxArtifactBytes {
		api.WriteError(writer, http.StatusRequestEntityTooLarge, "file_too_large", "File exceeds 10 MiB.", "")
		return
	}
	body := http.MaxBytesReader(writer, request.Body, api.MaxArtifactBytes)
	defer body.Close()

	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		log.Printf("generate artifact ID: %v", err)
		api.WriteError(writer, http.StatusInternalServerError, "store_error", "Could not save artifact.", "")
		return
	}
	id := hex.EncodeToString(random[:])
	var err error
	if headers := request.Header.Values(api.SubmissionMetadataHeader); len(headers) != 0 {
		metadata, valid := parseMetadata(headers, id)
		if !valid {
			api.WriteError(writer, http.StatusBadRequest, "invalid_submission_metadata", "Invalid submission metadata.", "")
			return
		}
		err = service.publishSubmission(metadata, body)
	} else {
		err = files.Publish(filepath.Join(service.directory, id), body)
	}
	if err != nil {
		var sizeError *http.MaxBytesError
		if errors.As(err, &sizeError) {
			api.WriteError(writer, http.StatusRequestEntityTooLarge, "file_too_large", "File exceeds 10 MiB.", "")
			return
		}
		log.Printf("save artifact %s: %v", id, err)
		api.WriteError(writer, http.StatusInternalServerError, "store_error", "Could not save artifact.", "")
		return
	}
	api.JSON(writer, http.StatusCreated, api.Artifact{ArtifactID: id})
}

func (service handler) get(writer http.ResponseWriter, request *http.Request) {
	id := request.PathValue("artifact_id")
	if !api.ValidID(id) {
		api.WriteError(writer, http.StatusBadRequest, "invalid_artifact_id", "Invalid artifact ID.", "")
		return
	}
	file, err := service.openArtifact(id)
	if errors.Is(err, os.ErrNotExist) {
		api.WriteError(writer, http.StatusNotFound, "artifact_not_found", "Artifact was not found.", "")
		return
	}
	if err != nil {
		log.Printf("open artifact %s: %v", id, err)
		api.WriteError(writer, http.StatusInternalServerError, "store_error", "Could not read artifact.", "")
		return
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		log.Printf("stat artifact %s: %v", id, err)
		api.WriteError(writer, http.StatusInternalServerError, "store_error", "Could not read artifact.", "")
		return
	}
	writer.Header().Set("Content-Type", "application/octet-stream")
	writer.Header().Set("Content-Length", strconv.FormatInt(stat.Size(), 10))
	if _, err := io.Copy(writer, file); err != nil {
		log.Printf("send artifact %s: %v", id, err)
	}
}
