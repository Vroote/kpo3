package analyze

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"vyshbuild/internal/api"
	"vyshbuild/internal/files"
)

type handler struct {
	directory string
	storeURL  string
	client    *http.Client
}

func NewHandler(directory, storeURL string, client *http.Client) (http.Handler, error) {
	if err := os.MkdirAll(directory, 0o750); err != nil {
		return nil, fmt.Errorf("create report directory: %w", err)
	}
	service := handler{directory: directory, storeURL: strings.TrimRight(storeURL, "/"), client: client}
	mux := api.NewMux()
	mux.HandleFunc("POST /reports", service.create)
	mux.HandleFunc("GET /submissions/{submission_id}/report", service.get)
	mux.HandleFunc("GET /assignments/{assignment_id}/reports", service.list)
	return mux, nil
}

func (service handler) create(writer http.ResponseWriter, request *http.Request) {
	var build api.BuildRequest
	body := http.MaxBytesReader(writer, request.Body, 4096)
	defer body.Close()
	err := api.DecodeJSON(body, &build)
	if err != nil || !build.Valid() {
		api.WriteError(writer, http.StatusBadRequest, "invalid_build_request", "Invalid build request.", "")
		return
	}
	build.CreatedAt = build.CreatedAt.UTC()

	previous, err := service.read(build.ArtifactID)
	if err == nil {
		writeExistingReport(writer, build, previous)
		return
	}
	if !errors.Is(err, os.ErrNotExist) {
		writeReportError(writer, err, build.ArtifactID)
		return
	}

	contents, status, code, message := service.readArtifact(request, build.ArtifactID)
	if status != http.StatusOK {
		api.WriteError(writer, status, code, message, build.ArtifactID)
		return
	}
	success, details := checkArtifact(build.Filename, contents)
	report := api.Report{
		SubmissionID: build.ArtifactID,
		BuildRequest: build,
		CheckedAt:    time.Now().UTC(),
		Status:       "failed",
		Success:      success,
		Details:      details,
	}
	if success {
		report.Status = "passed"
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		writeReportError(writer, err, build.ArtifactID)
		return
	}
	err = files.Publish(service.reportPath(build.ArtifactID), bytes.NewReader(encoded))
	if errors.Is(err, os.ErrExist) {
		previous, readErr := service.read(build.ArtifactID)
		if readErr != nil {
			writeReportError(writer, readErr, build.ArtifactID)
			return
		}
		writeExistingReport(writer, build, previous)
		return
	}
	if err != nil {
		writeReportError(writer, err, build.ArtifactID)
		return
	}
	api.JSON(writer, http.StatusCreated, report)
}

func (service handler) readArtifact(request *http.Request, id string) ([]byte, int, string, string) {
	upstream, err := http.NewRequestWithContext(request.Context(), http.MethodGet, service.storeURL+"/artifacts/"+id, nil)
	if err != nil {
		log.Printf("construct Store request: %v", err)
		return nil, http.StatusBadGateway, "store_bad_response", "Could not request the artifact from Store."
	}
	response, err := service.client.Do(upstream)
	if err != nil {
		if os.IsTimeout(err) {
			return nil, http.StatusGatewayTimeout, "store_timeout", "Store did not respond in time."
		}
		log.Printf("request artifact %s from Store: %v", id, err)
		return nil, http.StatusServiceUnavailable, "store_unavailable", "Store is unavailable."
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNotFound:
		return nil, http.StatusNotFound, "artifact_not_found", "Artifact was not found in Store."
	case http.StatusServiceUnavailable:
		return nil, http.StatusServiceUnavailable, "store_unavailable", "Store is unavailable."
	case http.StatusGatewayTimeout:
		return nil, http.StatusGatewayTimeout, "store_timeout", "Store did not respond in time."
	case http.StatusOK:
	default:
		return nil, http.StatusBadGateway, "store_bad_response", "Store could not provide the artifact."
	}
	contents, err := io.ReadAll(io.LimitReader(response.Body, api.MaxArtifactBytes+1))
	if os.IsTimeout(err) {
		return nil, http.StatusGatewayTimeout, "store_timeout", "Store did not send the artifact in time."
	}
	if err != nil || len(contents) > api.MaxArtifactBytes {
		log.Printf("read artifact %s from Store: bytes=%d error=%v", id, len(contents), err)
		return nil, http.StatusBadGateway, "store_bad_response", "Store sent an invalid artifact response."
	}
	return contents, http.StatusOK, "", ""
}

func (service handler) get(writer http.ResponseWriter, request *http.Request) {
	id := request.PathValue("submission_id")
	if !api.ValidID(id) {
		api.WriteError(writer, http.StatusBadRequest, "invalid_submission_id", "Invalid submission ID.", "")
		return
	}
	report, err := service.read(id)
	if errors.Is(err, os.ErrNotExist) {
		api.WriteError(writer, http.StatusNotFound, "report_not_found", "Build report was not found.", "")
		return
	}
	if err != nil {
		writeReportError(writer, err, "")
		return
	}
	api.JSON(writer, http.StatusOK, report)
}

func (service handler) list(writer http.ResponseWriter, request *http.Request) {
	assignment := request.PathValue("assignment_id")
	if !api.ValidAssignment(assignment) {
		api.WriteError(writer, http.StatusBadRequest, "invalid_assignment_id", "Invalid assignment ID.", "")
		return
	}
	entries, err := os.ReadDir(service.directory)
	if err != nil {
		writeReportError(writer, err, "")
		return
	}

	reports := make([]api.Report, 0)
	for _, entry := range entries {
		id, found := strings.CutSuffix(entry.Name(), ".json")
		if entry.IsDir() || !found || !api.ValidID(id) {
			continue
		}
		report, err := service.read(id)
		if err != nil {
			writeReportError(writer, err, "")
			return
		}
		if report.AssignmentID == assignment {
			reports = append(reports, report)
		}
	}
	api.JSON(writer, http.StatusOK, api.Summary{AssignmentID: assignment, Reports: reports})
}

func (service handler) reportPath(id string) string {
	return filepath.Join(service.directory, id+".json")
}

func (service handler) read(id string) (api.Report, error) {
	var report api.Report
	contents, err := os.ReadFile(service.reportPath(id))
	if err != nil {
		return report, err
	}
	err = json.Unmarshal(contents, &report)
	return report, err
}

func writeExistingReport(writer http.ResponseWriter, build api.BuildRequest, report api.Report) {
	if !build.Same(report.BuildRequest) {
		api.WriteError(writer, http.StatusConflict, "report_conflict", "This artifact already has a report with different metadata.", build.ArtifactID)
		return
	}
	api.JSON(writer, http.StatusOK, report)
}

func writeReportError(writer http.ResponseWriter, err error, id string) {
	log.Printf("report storage: %v", err)
	api.WriteError(writer, http.StatusInternalServerError, "report_storage_error", "Could not access report storage.", id)
}
