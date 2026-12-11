package store

import (
	"errors"
	"log"
	"net/http"
	"os"

	"vyshbuild/internal/api"
)

const maxReportBytes = 16 << 10

func (service handler) getSubmission(writer http.ResponseWriter, request *http.Request) {
	metadata, ok := service.submissionMetadata(writer, request)
	if !ok {
		return
	}
	record, err := service.submissionRecord(metadata)
	if err != nil {
		writeSubmissionError(writer, err, metadata.ArtifactID)
		return
	}
	api.JSON(writer, http.StatusOK, record)
}

func (service handler) listSubmissions(writer http.ResponseWriter, request *http.Request) {
	assignment := request.PathValue("assignment_id")
	if !api.ValidAssignment(assignment) {
		api.WriteError(writer, http.StatusBadRequest, "invalid_assignment_id", "Invalid assignment ID.", "")
		return
	}
	entries, err := os.ReadDir(service.directory)
	if err != nil {
		writeSubmissionError(writer, err, "")
		return
	}

	records := make([]api.SubmissionRecord, 0)
	for _, entry := range entries {
		id := entry.Name()
		if !entry.IsDir() || !api.ValidID(id) {
			continue
		}
		metadata, err := service.readMetadata(id)
		if err != nil {
			writeSubmissionError(writer, err, id)
			return
		}
		if metadata.AssignmentID != assignment {
			continue
		}
		record, err := service.submissionRecord(metadata)
		if err != nil {
			writeSubmissionError(writer, err, id)
			return
		}
		records = append(records, record)
	}
	api.JSON(writer, http.StatusOK, api.StoredSubmissions{AssignmentID: assignment, Submissions: records})
}

func (service handler) putReport(writer http.ResponseWriter, request *http.Request) {
	metadata, ok := service.submissionMetadata(writer, request)
	if !ok {
		return
	}
	id := metadata.ArtifactID
	body := http.MaxBytesReader(writer, request.Body, maxReportBytes)
	defer body.Close()

	report, err := decodeReport(body)
	if err != nil {
		var sizeError *http.MaxBytesError
		if errors.As(err, &sizeError) {
			api.WriteError(writer, http.StatusRequestEntityTooLarge, "report_too_large", "Build report exceeds 16 KiB.", id)
			return
		}
		api.WriteError(writer, http.StatusBadRequest, "invalid_report", "Invalid build report.", id)
		return
	}
	if !metadata.Same(report.BuildRequest) {
		api.WriteError(writer, http.StatusConflict, "report_conflict", "Report metadata does not match the submission.", id)
		return
	}
	err = service.publishReport(metadata, report)
	if errors.Is(err, errReportConflict) {
		api.WriteError(writer, http.StatusConflict, "report_conflict", "A different report has already been saved.", id)
		return
	}
	if err != nil {
		writeSubmissionError(writer, err, id)
		return
	}
	writer.WriteHeader(http.StatusNoContent)
}

func (service handler) submissionRecord(metadata api.BuildRequest) (api.SubmissionRecord, error) {
	report, err := service.readReport(metadata)
	return api.SubmissionRecord{BuildRequest: metadata, Report: report}, err
}

func (service handler) submissionMetadata(writer http.ResponseWriter, request *http.Request) (api.BuildRequest, bool) {
	id := request.PathValue("submission_id")
	if !api.ValidID(id) {
		api.WriteError(writer, http.StatusBadRequest, "invalid_submission_id", "Invalid submission ID.", "")
		return api.BuildRequest{}, false
	}
	metadata, err := service.readMetadata(id)
	if errors.Is(err, os.ErrNotExist) {
		api.WriteError(writer, http.StatusNotFound, "submission_not_found", "Submission was not found.", "")
		return api.BuildRequest{}, false
	}
	if err != nil {
		writeSubmissionError(writer, err, id)
		return api.BuildRequest{}, false
	}
	return metadata, true
}

func writeSubmissionError(writer http.ResponseWriter, err error, id string) {
	log.Printf("submission storage: %v", err)
	api.WriteError(writer, http.StatusInternalServerError, "store_error", "Could not access submission storage.", id)
}
