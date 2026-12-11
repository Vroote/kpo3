package tests

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"vyshbuild/internal/analyze"
	"vyshbuild/internal/api"
	"vyshbuild/internal/gateway"
	"vyshbuild/internal/store"
)

func TestGatewayRejectsInvalidAnalyzeSuccess(t *testing.T) {
	const knownID = "94f4d0d11f6b479cbbeb0d71ba714c56"
	const reportPath = "/submissions/" + knownID + "/report"
	const summaryPath = "/assignments/hw3/reports"
	const errorCode = "analyze_bad_response"

	storeHandler, err := store.NewHandler(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	storage := httptest.NewServer(storeHandler)
	t.Cleanup(storage.Close)

	analyze := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		switch request.Method + " " + request.URL.Path {
		case "GET " + reportPath:
			_, _ = io.WriteString(writer, "{}")
		case "GET " + summaryPath:
			_, _ = io.WriteString(writer, `{"assignment_id":"other","reports":[]}`)
		case "POST /reports":
			var input struct {
				ArtifactID string `json:"artifact_id"`
			}
			if err := json.NewDecoder(request.Body).Decode(&input); err != nil || input.ArtifactID == "" {
				t.Errorf("Analyze expected an artifact ID, got %q with error %v", input.ArtifactID, err)
				writer.WriteHeader(http.StatusBadRequest)
				return
			}
			writer.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(writer).Encode(map[string]string{
				"artifact_id":   input.ArtifactID,
				"submission_id": input.ArtifactID,
			})
		default:
			t.Errorf("unexpected request to Analyze: %s %s", request.Method, request.URL.Path)
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(analyze.Close)

	server := httptest.NewServer(gateway.NewHandler(storage.URL, analyze.URL, analyze.Client()))
	t.Cleanup(server.Close)
	api := httpAPI{url: server.URL, client: server.Client()}

	cases := []struct {
		name string
		path string
	}{
		{"EmptyReport", reportPath},
		{"ForeignAssignmentJSON", summaryPath},
		{"ForeignAssignmentHTML", "/assignments/hw3/view"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var response errorResponse
			api.getJSON(t, test.path, http.StatusBadGateway, &response)
			checkError(t, response, false)
			if response.Error.Code != errorCode {
				t.Fatalf("got error code %q, want %q", response.Error.Code, errorCode)
			}
		})
	}

	t.Run("IncompleteSubmissionReport", func(t *testing.T) {
		response := api.submitError(t, "Student", "hw3", "main.cpp", []byte(source), http.StatusBadGateway, true)
		if response.Error.Code != errorCode {
			t.Fatalf("got error code %q, want %q", response.Error.Code, errorCode)
		}
		storeAPI := httpAPI{url: storage.URL, client: storage.Client()}
		storeAPI.checkArtifact(t, response.Error.ArtifactID, source)
	})
}

func TestRetryReturnsReportWhenStoreCannotSaveCopy(t *testing.T) {
	storeHandler, err := store.NewHandler(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var copyFailureStatus atomic.Int32
	copyFailureStatus.Store(http.StatusServiceUnavailable)
	storage := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if status := int(copyFailureStatus.Load()); request.Method == http.MethodPut && status != 0 {
			if status == http.StatusInternalServerError {
				api.WriteError(writer, status, "store_error", "Could not access submission storage.", "")
			} else {
				writer.WriteHeader(status)
			}
			return
		}
		storeHandler.ServeHTTP(writer, request)
	}))
	t.Cleanup(storage.Close)
	analyzeHandler, err := analyze.NewHandler(t.TempDir(), storage.URL, storage.Client())
	if err != nil {
		t.Fatal(err)
	}
	analysis := httptest.NewServer(analyzeHandler)
	t.Cleanup(analysis.Close)
	server := httptest.NewServer(gateway.NewHandler(storage.URL, analysis.URL, analysis.Client()))
	t.Cleanup(server.Close)
	api := httpAPI{url: server.URL, client: server.Client()}

	failure := api.submitError(t, "Student", "copy-outage", "main.cpp", []byte(source), http.StatusServiceUnavailable, true)
	id := failure.Error.ArtifactID
	path := "/submissions/" + id
	var completed report
	api.getJSON(t, path+"/report", http.StatusOK, &completed)
	checkReport(t, completed, "Student", "copy-outage", "main.cpp", "passed", true)

	for _, status := range []int32{http.StatusServiceUnavailable, http.StatusInternalServerError, 0} {
		copyFailureStatus.Store(status)
		var retried report
		body, contentType := api.request(t, http.MethodPost, path+"/retry", "", nil, http.StatusOK)
		decodeJSON(t, body, contentType, &retried)
		if !reflect.DeepEqual(retried, completed) {
			t.Fatalf("retried report changed (Store failure status: %d): %#v", status, retried)
		}
	}
	var record struct {
		Report *report `json:"report"`
	}
	storeAPI := httpAPI{url: storage.URL, client: storage.Client()}
	storeAPI.getJSON(t, path, http.StatusOK, &record)
	if !reflect.DeepEqual(record.Report, &completed) {
		t.Fatalf("retry after Store recovery did not save the report: %#v", record.Report)
	}
}
