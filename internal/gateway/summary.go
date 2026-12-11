package gateway

import (
	"log"
	"net/http"
	"sort"

	"vyshbuild/internal/api"
)

type assignmentSummary struct {
	AssignmentID string             `json:"assignment_id"`
	Reports      []submissionResult `json:"reports"`
	Partial      bool               `json:"partial,omitempty"`
}

func (service handler) list(writer http.ResponseWriter, request *http.Request) {
	summary, ok := service.summary(writer, request)
	if ok {
		api.JSON(writer, http.StatusOK, summary)
	}
}

func (service handler) view(writer http.ResponseWriter, request *http.Request) {
	summary, ok := service.summary(writer, request)
	if !ok {
		return
	}
	writer.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := summaryPage.Execute(writer, summary); err != nil {
		log.Printf("write assignment view: %v", err)
	}
}

func (service handler) summary(writer http.ResponseWriter, request *http.Request) (assignmentSummary, bool) {
	assignment := request.PathValue("assignment_id")
	if !api.ValidAssignment(assignment) {
		api.WriteError(writer, http.StatusBadRequest, "invalid_assignment_id", "Invalid assignment ID.", "")
		return assignmentSummary{}, false
	}
	reports, analysisFailure := service.analyzedSummary(request, assignment)
	if analysisFailure != nil && !analysisFailure.unavailable() {
		analysisFailure.write(writer, "")
		return assignmentSummary{}, false
	}
	records, storeFailure := service.storedSubmissions(request, assignment)
	if storeFailure != nil && (analysisFailure != nil || !storeFailure.unavailable()) {
		storeFailure.write(writer, "")
		return assignmentSummary{}, false
	}

	entries := make(map[string]submissionResult, len(records)+len(reports))
	for _, record := range records {
		entry := pending(record.BuildRequest)
		if record.Report != nil {
			entry = completed(*record.Report)
		}
		entries[entry.SubmissionID] = entry
	}
	for _, report := range reports {
		if entry, found := entries[report.SubmissionID]; found && !report.BuildRequest.Same(entry.BuildRequest) {
			badResponse("analyze", "Analyze").write(writer, "")
			return assignmentSummary{}, false
		}
		entries[report.SubmissionID] = completed(report)
	}

	summary := assignmentSummary{
		AssignmentID: assignment,
		Reports:      make([]submissionResult, 0, len(entries)),
		Partial:      analysisFailure != nil || storeFailure != nil,
	}
	for _, entry := range entries {
		summary.Reports = append(summary.Reports, entry)
	}
	sort.Slice(summary.Reports, func(i, j int) bool {
		first, second := summary.Reports[i], summary.Reports[j]
		if first.CreatedAt.Equal(second.CreatedAt) {
			return first.SubmissionID < second.SubmissionID
		}
		return first.CreatedAt.After(second.CreatedAt)
	})
	return summary, true
}

func (service handler) analyzedSummary(request *http.Request, assignment string) ([]api.Report, *upstreamError) {
	var result struct {
		AssignmentID string               `json:"assignment_id"`
		Reports      []api.ReportResponse `json:"reports"`
	}
	failure := service.analyze(request, http.MethodGet, "/assignments/"+assignment+"/reports", nil, &result)
	if failure != nil {
		return nil, failure
	}
	if result.AssignmentID != assignment || result.Reports == nil {
		return nil, badResponse("analyze", "Analyze")
	}
	reports := make([]api.Report, 0, len(result.Reports))
	for _, entry := range result.Reports {
		report, valid := entry.Validated()
		if !valid || report.AssignmentID != assignment {
			return nil, badResponse("analyze", "Analyze")
		}
		reports = append(reports, report)
	}
	return reports, nil
}
