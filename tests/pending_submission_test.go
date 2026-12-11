package tests

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func checkPendingSubmissionRecovery(t *testing.T, api httpAPI, store, analyze *service) {
	t.Helper()
	const assignment = "pending-recovery"
	const student = "Pending Student"
	const filename = "pending.cpp"
	const summaryPath = "/assignments/" + assignment + "/reports"

	completed := api.submitReport(t, "Completed Student", assignment, "completed.cpp", []byte(source))
	checkReport(t, completed, "Completed Student", assignment, "completed.cpp", "passed", true)
	analyze.stop()
	t.Cleanup(func() {
		if analyze.cmd == nil {
			analyze.start(t)
		}
	})

	uploadFailure := api.submitError(t, student, assignment, filename, []byte(source), http.StatusServiceUnavailable, true)
	id := uploadFailure.Error.ArtifactID
	reportPath := "/submissions/" + id + "/report"
	retryPath := "/submissions/" + id + "/retry"
	if id == completed.SubmissionID {
		t.Fatal("two submissions share an ID")
	}

	var createdAt time.Time
	t.Run("PendingReportWhileAnalyzeIsDown", func(t *testing.T) {
		var raw json.RawMessage
		api.getJSON(t, reportPath, http.StatusOK, &raw)
		createdAt = checkPendingReport(t, raw, id, student, assignment, filename).CreatedAt
	})
	t.Run("SummaryWhileAnalyzeIsDown", func(t *testing.T) {
		pending, previous := readTwoSummaries(t, api, summaryPath, assignment, id, completed.SubmissionID)
		checkPendingReport(t, pending, id, student, assignment, filename)
		if loaded := decodeReport(t, previous); !reflect.DeepEqual(loaded, completed) {
			t.Fatalf("completed report changed while Analyze is down: %#v", loaded)
		}
	})
	t.Run("HTMLWhileAnalyzeIsDown", func(t *testing.T) {
		body, contentType := api.request(t, http.MethodGet, "/assignments/"+assignment+"/view", "", nil, http.StatusOK)
		page := string(body)
		if contentType != "text/html" || !strings.Contains(page, student) || !strings.Contains(page, filename) ||
			!strings.Contains(page, "Completed Student") || !strings.Contains(page, "completed.cpp") ||
			!strings.Contains(page, "Ожидает проверки") {
			t.Fatalf("HTML summary is missing a pending or completed submission: %s %s", contentType, page)
		}
	})
	t.Run("PendingReportSurvivesStoreRestart", func(t *testing.T) {
		store.stop()
		store.start(t)
		var raw json.RawMessage
		api.getJSON(t, reportPath, http.StatusOK, &raw)
		item := checkPendingReport(t, raw, id, student, assignment, filename)
		if !createdAt.IsZero() && !item.CreatedAt.Equal(createdAt) {
			t.Fatalf("submission time changed after Store restart: %v, want %v", item.CreatedAt, createdAt)
		}
		createdAt = item.CreatedAt
	})
	t.Run("RetryWhileAnalyzeIsDown", func(t *testing.T) {
		var response errorResponse
		payload, contentType := api.request(t, http.MethodPost, retryPath, "", nil, http.StatusServiceUnavailable)
		decodeJSON(t, payload, contentType, &response)
		checkError(t, response, true)
		if response.Error.ArtifactID != id {
			t.Fatalf("retry error refers to artifact %q, want %q", response.Error.ArtifactID, id)
		}
	})
	t.Run("RetryUnknownSubmission", func(t *testing.T) {
		var response errorResponse
		const path = "/submissions/94f4d0d11f6b479cbbeb0d71ba714c56/retry"
		payload, contentType := api.request(t, http.MethodPost, path, "", nil, http.StatusNotFound)
		decodeJSON(t, payload, contentType, &response)
		checkError(t, response, false)
	})

	analyze.start(t)
	retry := func(t *testing.T) report {
		t.Helper()
		var result report
		payload, contentType := api.request(t, http.MethodPost, retryPath, "", nil, http.StatusOK)
		decodeJSON(t, payload, contentType, &result)
		checkReport(t, result, student, assignment, filename, "passed", true)
		if result.SubmissionID != id || result.ArtifactID != id ||
			(!createdAt.IsZero() && !result.CreatedAt.Equal(createdAt)) {
			t.Fatalf("retry changed submission identity or time: %#v", result)
		}
		return result
	}
	var results [2]report
	if !t.Run("ConcurrentRetryAfterRecovery", func(t *testing.T) {
		for i, name := range []string{"First", "Second"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				results[i] = retry(t)
			})
		}
	}) {
		return
	}
	if !reflect.DeepEqual(results[0], results[1]) {
		t.Fatalf("concurrent retries returned different reports: %#v and %#v", results[0], results[1])
	}
	t.Run("RepeatedRetryReturnsSameReport", func(t *testing.T) {
		if actual := retry(t); !reflect.DeepEqual(actual, results[0]) {
			t.Fatalf("repeated retry changed the report: %#v, want %#v", actual, results[0])
		}
		updated, previous := readTwoSummaries(t, api, summaryPath, assignment, id, completed.SubmissionID)
		if !reflect.DeepEqual(decodeReport(t, updated), results[0]) || !reflect.DeepEqual(decodeReport(t, previous), completed) {
			t.Fatal("summary does not contain one copy of each completed report")
		}
	})
}

func checkPendingReport(t *testing.T, raw json.RawMessage, id, student, assignment, filename string) report {
	t.Helper()
	item := decodeReport(t, raw)
	var pending struct {
		Success   json.RawMessage `json:"success"`
		CheckedAt json.RawMessage `json:"checked_at"`
	}
	if err := json.Unmarshal(raw, &pending); err != nil {
		t.Fatal(err)
	}
	if item.SubmissionID != id || item.ArtifactID != id || item.Student != student ||
		item.AssignmentID != assignment || item.Filename != filename || item.Status != "pending" ||
		item.CreatedAt.IsZero() || string(pending.Success) != "null" || string(pending.CheckedAt) != "null" {
		t.Fatalf("unexpected pending report: %s", raw)
	}
	return item
}

func decodeReport(t *testing.T, raw json.RawMessage) report {
	t.Helper()
	var item report
	if err := json.Unmarshal(raw, &item); err != nil {
		t.Fatalf("decode report %s: %v", raw, err)
	}
	return item
}

func readTwoSummaries(t *testing.T, api httpAPI, path, assignment, firstID, secondID string) (json.RawMessage, json.RawMessage) {
	t.Helper()
	var listed struct {
		AssignmentID string            `json:"assignment_id"`
		Reports      []json.RawMessage `json:"reports"`
	}
	api.getJSON(t, path, http.StatusOK, &listed)
	if listed.AssignmentID != assignment || len(listed.Reports) != 2 {
		t.Fatalf("unexpected assignment summary: %#v", listed)
	}
	byID := make(map[string]json.RawMessage, len(listed.Reports))
	for _, raw := range listed.Reports {
		byID[decodeReport(t, raw).SubmissionID] = raw
	}
	if byID[firstID] == nil || byID[secondID] == nil {
		t.Fatalf("summary does not contain each expected ID exactly once: %s", listed.Reports)
	}
	return byID[firstID], byID[secondID]
}
