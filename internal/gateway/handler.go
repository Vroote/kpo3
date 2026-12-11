package gateway

import (
	"errors"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"vyshbuild/internal/api"
)

const maxSubmissionBytes = api.MaxArtifactBytes + (64 << 10)

type handler struct {
	storeURL   string
	analyzeURL string
	client     *http.Client
}

func NewHandler(storeURL, analyzeURL string, client *http.Client) http.Handler {
	service := handler{
		storeURL:   strings.TrimRight(storeURL, "/"),
		analyzeURL: strings.TrimRight(analyzeURL, "/"),
		client:     client,
	}
	mux := api.NewMux()
	mux.HandleFunc("POST /submissions", service.create)
	mux.HandleFunc("GET /submissions/{submission_id}/report", service.get)
	mux.HandleFunc("POST /submissions/{submission_id}/retry", service.retry)
	mux.HandleFunc("GET /assignments/{assignment_id}/reports", service.list)
	mux.HandleFunc("GET /assignments/{assignment_id}/view", service.view)
	return mux
}

func (service handler) create(writer http.ResponseWriter, request *http.Request) {
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" {
		api.WriteError(writer, http.StatusUnsupportedMediaType, "unsupported_media_type", "Send the submission as multipart/form-data.", "")
		return
	}
	if request.ContentLength > maxSubmissionBytes {
		api.WriteError(writer, http.StatusRequestEntityTooLarge, "file_too_large", "File exceeds 10 MiB or multipart metadata is too large.", "")
		return
	}
	request.Body = http.MaxBytesReader(writer, request.Body, maxSubmissionBytes)
	if err := request.ParseMultipartForm(1 << 20); err != nil {
		var sizeError *http.MaxBytesError
		if errors.As(err, &sizeError) || errors.Is(err, multipart.ErrMessageTooLarge) {
			api.WriteError(writer, http.StatusRequestEntityTooLarge, "file_too_large", "File exceeds 10 MiB or multipart metadata is too large.", "")
			return
		}
		api.WriteError(writer, http.StatusBadRequest, "invalid_multipart", "Could not read the multipart submission.", "")
		return
	}
	defer request.MultipartForm.RemoveAll()

	values := request.MultipartForm.Value
	var student string
	if entries := values["student"]; len(entries) == 1 {
		student = strings.TrimSpace(entries[0])
	}
	if !api.ValidStudent(student) {
		api.WriteError(writer, http.StatusBadRequest, "invalid_student", "Supply one non-empty student name of up to 200 bytes.", "")
		return
	}
	var assignment string
	if entries := values["assignment_id"]; len(entries) == 1 {
		assignment = entries[0]
	}
	if !api.ValidAssignment(assignment) {
		api.WriteError(writer, http.StatusBadRequest, "invalid_assignment_id", "Supply one assignment ID with 1 to 64 ASCII letters, digits, hyphens or underscores.", "")
		return
	}
	uploads := request.MultipartForm.File["file"]
	if len(uploads) != 1 || !api.ValidFilename(uploads[0].Filename) {
		api.WriteError(writer, http.StatusBadRequest, "invalid_file", "Supply one file with a valid filename of up to 255 bytes.", "")
		return
	}
	upload := uploads[0]
	if upload.Size > api.MaxArtifactBytes {
		api.WriteError(writer, http.StatusRequestEntityTooLarge, "file_too_large", "File exceeds 10 MiB.", "")
		return
	}
	file, err := upload.Open()
	if err != nil {
		log.Printf("read uploaded file: %v", err)
		api.WriteError(writer, http.StatusInternalServerError, "upload_error", "Could not read the uploaded file.", "")
		return
	}
	defer file.Close()

	build := api.BuildRequest{
		Student:      student,
		AssignmentID: assignment,
		Filename:     upload.Filename,
		CreatedAt:    time.Now().UTC(),
	}
	artifact, failure := service.saveArtifact(request, file, upload.Size, build)
	if failure != nil {
		failure.write(writer, "")
		return
	}
	build.ArtifactID = artifact.ArtifactID
	report, failure := service.analyzeSubmission(request, build)
	if failure != nil {
		failure.write(writer, build.ArtifactID)
		return
	}
	api.JSON(writer, http.StatusCreated, report)
}

func (service handler) analyze(request *http.Request, method, route string, body io.Reader, output any) *upstreamError {
	upstream, err := http.NewRequestWithContext(request.Context(), method, service.analyzeURL+route, body)
	if err != nil {
		log.Printf("construct Analyze request: %v", err)
		return badResponse("analyze", "Analyze")
	}
	if body != nil {
		upstream.Header.Set("Content-Type", "application/json")
	}
	response, failure := service.call(upstream, "analyze", "Analyze")
	if failure != nil {
		return failure
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK || (method == http.MethodPost && response.StatusCode == http.StatusCreated) {
		err := api.DecodeJSON(response.Body, output)
		if err != nil {
			return readError(err, "analyze", "Analyze")
		}
		return nil
	}

	failure = statusError(response.StatusCode, "analyze", "Analyze")
	var envelope api.ErrorResponse
	if err := api.DecodeJSON(response.Body, &envelope); err != nil {
		return failure
	}
	switch envelope.Error.Code {
	case "store_unavailable", "store_timeout", "store_bad_response":
		return &upstreamError{status: response.StatusCode, code: envelope.Error.Code, message: envelope.Error.Message}
	case "report_not_found":
		if method == http.MethodGet && response.StatusCode == http.StatusNotFound {
			return &upstreamError{status: response.StatusCode, code: envelope.Error.Code, message: envelope.Error.Message}
		}
	}
	return failure
}
