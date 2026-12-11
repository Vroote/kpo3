package api

// Pointer fields detect absent values that would otherwise decode as false or empty strings.
type ReportResponse struct {
	Report
	Success *bool     `json:"success"`
	Details []*string `json:"details"`
}

func (response ReportResponse) Validated() (Report, bool) {
	report := response.Report
	if !report.BuildRequest.Valid() || report.ArtifactID != report.SubmissionID || report.CheckedAt.IsZero() ||
		response.Success == nil || response.Details == nil {
		return Report{}, false
	}

	report.Success = *response.Success
	expectedStatus := "failed"
	if report.Success {
		expectedStatus = "passed"
	}
	if report.Status != expectedStatus {
		return Report{}, false
	}

	report.Details = make([]string, len(response.Details))
	for index, detail := range response.Details {
		if detail == nil {
			return Report{}, false
		}
		report.Details[index] = *detail
	}
	return report, true
}
