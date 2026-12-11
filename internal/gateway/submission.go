package gateway

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"vyshbuild/internal/api"
)

type submissionResult struct {
	SubmissionID string `json:"submission_id"`
	api.BuildRequest
	CheckedAt *time.Time `json:"checked_at"`
	Status    string     `json:"status"`
	Success   *bool      `json:"success"`
	Details   []string   `json:"details"`
}

func pending(build api.BuildRequest) submissionResult {
	return submissionResult{
		SubmissionID: build.ArtifactID,
		BuildRequest: build,
		Status:       "pending",
		Details:      []string{},
	}
}

func completed(report api.Report) submissionResult {
	return submissionResult{
		SubmissionID: report.SubmissionID,
		BuildRequest: report.BuildRequest,
		CheckedAt:    &report.CheckedAt,
		Status:       report.Status,
		Success:      &report.Success,
		Details:      report.Details,
	}
}

func (service handler) get(writer http.ResponseWriter, request *http.Request) {
	id := submissionID(writer, request)
	if id == "" {
		return
	}
	report, analysisFailure := service.analyzedReport(request, id)
	if analysisFailure == nil {
		api.JSON(writer, http.StatusOK, report)
		return
	}
	if analysisFailure.status != http.StatusNotFound && !analysisFailure.unavailable() {
		analysisFailure.write(writer, "")
		return
	}
	record, failure := service.storedSubmission(request, id)
	if failure != nil {
		if failure.status == http.StatusNotFound && analysisFailure.unavailable() {
			failure = analysisFailure
		}
		failure.write(writer, "")
		return
	}
	if record.Report != nil {
		api.JSON(writer, http.StatusOK, record.Report)
		return
	}
	api.JSON(writer, http.StatusOK, pending(record.BuildRequest))
}

func (service handler) retry(writer http.ResponseWriter, request *http.Request) {
	id := submissionID(writer, request)
	if id == "" {
		return
	}
	record, failure := service.storedSubmission(request, id)
	if failure != nil {
		if failure.status != http.StatusNotFound && !failure.unavailable() {
			failure.write(writer, "")
			return
		}
		// Analyze can return a completed report without reaching Store.
		report, analysisFailure := service.analyzedReport(request, id)
		if analysisFailure != nil {
			if analysisFailure.status == http.StatusNotFound || analysisFailure.unavailable() {
				analysisFailure = failure
			}
			analysisFailure.write(writer, "")
			return
		}
		api.JSON(writer, http.StatusOK, report)
		return
	}
	if record.Report != nil {
		api.JSON(writer, http.StatusOK, record.Report)
		return
	}
	report, failure := service.analyzeSubmission(request, record.BuildRequest)
	if failure == nil || report.SubmissionID != "" && (failure.unavailable() || failure.code == storeReportWriteFailed) {
		api.JSON(writer, http.StatusOK, report)
		return
	}
	failure.write(writer, id)
}

func (service handler) analyzeSubmission(request *http.Request, build api.BuildRequest) (api.Report, *upstreamError) {
	body, err := json.Marshal(build)
	if err != nil {
		log.Printf("encode build request: %v", err)
		return api.Report{}, &upstreamError{
			status: http.StatusInternalServerError, code: "build_request_error", message: "Could not prepare the build request.",
		}
	}
	var result api.ReportResponse
	if failure := service.analyze(request, http.MethodPost, "/reports", bytes.NewReader(body), &result); failure != nil {
		return api.Report{}, failure
	}
	report, valid := result.Validated()
	if !valid || !report.BuildRequest.Same(build) {
		return api.Report{}, badResponse("analyze", "Analyze")
	}
	return report, service.storeReport(request, report)
}

func (service handler) analyzedReport(request *http.Request, id string) (api.Report, *upstreamError) {
	var result api.ReportResponse
	failure := service.analyze(request, http.MethodGet, "/submissions/"+id+"/report", nil, &result)
	if failure != nil {
		return api.Report{}, failure
	}
	report, valid := result.Validated()
	if !valid || report.SubmissionID != id {
		return api.Report{}, badResponse("analyze", "Analyze")
	}
	return report, nil
}

func submissionID(writer http.ResponseWriter, request *http.Request) string {
	id := request.PathValue("submission_id")
	if !api.ValidID(id) {
		api.WriteError(writer, http.StatusBadRequest, "invalid_submission_id", "Invalid submission ID.", "")
		return ""
	}
	return id
}

func submissionNotFound() *upstreamError {
	return &upstreamError{status: http.StatusNotFound, code: "submission_not_found", message: "Submission was not found."}
}
