package gateway

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"

	"vyshbuild/internal/api"
)

const storeReportWriteFailed = "store_report_write_failed"

type storedSubmissionResponse struct {
	api.BuildRequest
	Report *api.ReportResponse `json:"report"`
}

func (response storedSubmissionResponse) validated() (api.SubmissionRecord, bool) {
	record := api.SubmissionRecord{BuildRequest: response.BuildRequest}
	if !record.BuildRequest.Valid() {
		return api.SubmissionRecord{}, false
	}
	if response.Report != nil {
		report, valid := response.Report.Validated()
		if !valid || !report.BuildRequest.Same(record.BuildRequest) {
			return api.SubmissionRecord{}, false
		}
		record.Report = &report
	}
	return record, true
}

func (service handler) saveArtifact(request *http.Request, contents io.Reader, size int64, build api.BuildRequest) (api.Artifact, *upstreamError) {
	var artifact api.Artifact
	metadata, err := json.Marshal(build)
	if err != nil {
		log.Printf("encode submission metadata: %v", err)
		return artifact, badResponse("store", "Store")
	}
	if size == 0 {
		contents = http.NoBody
	}
	upstream, err := http.NewRequestWithContext(request.Context(), http.MethodPost, service.storeURL+"/artifacts", contents)
	if err != nil {
		log.Printf("construct Store request: %v", err)
		return artifact, badResponse("store", "Store")
	}
	upstream.Header.Set("Content-Type", "application/octet-stream")
	upstream.Header.Set(api.SubmissionMetadataHeader, base64.StdEncoding.EncodeToString(metadata))
	upstream.ContentLength = size
	if failure := service.store(upstream, http.StatusCreated, &artifact); failure != nil {
		return artifact, failure
	}
	if !api.ValidID(artifact.ArtifactID) {
		return artifact, badResponse("store", "Store")
	}
	return artifact, nil
}

func (service handler) storedSubmission(request *http.Request, id string) (api.SubmissionRecord, *upstreamError) {
	var result storedSubmissionResponse
	failure := service.storeJSON(request, http.MethodGet, "/submissions/"+id, nil, http.StatusOK, &result)
	if failure != nil {
		return api.SubmissionRecord{}, failure
	}
	record, valid := result.validated()
	if !valid || record.ArtifactID != id {
		return api.SubmissionRecord{}, badResponse("store", "Store")
	}
	return record, nil
}

func (service handler) storedSubmissions(request *http.Request, assignment string) ([]api.SubmissionRecord, *upstreamError) {
	var result struct {
		AssignmentID string                     `json:"assignment_id"`
		Submissions  []storedSubmissionResponse `json:"submissions"`
	}
	failure := service.storeJSON(request, http.MethodGet, "/assignments/"+assignment+"/submissions", nil, http.StatusOK, &result)
	if failure != nil {
		return nil, failure
	}
	if result.AssignmentID != assignment || result.Submissions == nil {
		return nil, badResponse("store", "Store")
	}
	records := make([]api.SubmissionRecord, 0, len(result.Submissions))
	for _, entry := range result.Submissions {
		record, valid := entry.validated()
		if !valid || record.AssignmentID != assignment {
			return nil, badResponse("store", "Store")
		}
		records = append(records, record)
	}
	return records, nil
}

func (service handler) storeReport(request *http.Request, report api.Report) *upstreamError {
	body, err := json.Marshal(report)
	if err != nil {
		log.Printf("encode completed report: %v", err)
		return badResponse("store", "Store")
	}
	return service.storeJSON(request, http.MethodPut, "/submissions/"+report.SubmissionID+"/report", bytes.NewReader(body), http.StatusNoContent, nil)
}

func (service handler) storeJSON(request *http.Request, method, route string, body io.Reader, status int, output any) *upstreamError {
	upstream, err := http.NewRequestWithContext(request.Context(), method, service.storeURL+route, body)
	if err != nil {
		log.Printf("construct Store request: %v", err)
		return badResponse("store", "Store")
	}
	if body != nil {
		upstream.Header.Set("Content-Type", "application/json")
	}
	return service.store(upstream, status, output)
}

func (service handler) store(request *http.Request, status int, output any) *upstreamError {
	response, failure := service.call(request, "store", "Store")
	if failure != nil {
		return failure
	}
	defer response.Body.Close()
	if response.StatusCode != status {
		if request.Method == http.MethodGet && response.StatusCode == http.StatusNotFound {
			var envelope api.ErrorResponse
			if api.DecodeJSON(response.Body, &envelope) == nil && envelope.Error.Code == "submission_not_found" {
				return submissionNotFound()
			}
		}
		if request.Method == http.MethodPut && response.StatusCode == http.StatusInternalServerError {
			var envelope api.ErrorResponse
			if api.DecodeJSON(response.Body, &envelope) == nil && envelope.Error.Code == "store_error" {
				return &upstreamError{status: http.StatusBadGateway, code: storeReportWriteFailed, message: "Store could not save the report copy."}
			}
		}
		return statusError(response.StatusCode, "store", "Store")
	}
	if output != nil {
		if err := api.DecodeJSON(response.Body, output); err != nil {
			return readError(err, "store", "Store")
		}
	}
	return nil
}
