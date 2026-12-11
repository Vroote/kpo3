package tests

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"html"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

type report struct {
	SubmissionID string    `json:"submission_id"`
	ArtifactID   string    `json:"artifact_id"`
	Student      string    `json:"student"`
	AssignmentID string    `json:"assignment_id"`
	Filename     string    `json:"filename"`
	CreatedAt    time.Time `json:"created_at"`
	CheckedAt    time.Time `json:"checked_at"`
	Status       string    `json:"status"`
	Success      bool      `json:"success"`
	Details      []string  `json:"details"`
}

type summary struct {
	AssignmentID string   `json:"assignment_id"`
	Reports      []report `json:"reports"`
}

type errorResponse struct {
	Error struct {
		Code       string `json:"code"`
		Message    string `json:"message"`
		ArtifactID string `json:"artifact_id"`
	} `json:"error"`
}

const source = "int main() { return 0; }\n"

func TestSystem(t *testing.T) {
	binDir := t.TempDir()
	build := exec.Command("go", "build", "-o", binDir+string(os.PathSeparator), "./cmd/...")
	build.Dir = ".."
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the three services: %v\n%s", err, output)
	}

	store := newService(t, binDir, "store", []string{"DATA_DIR=" + t.TempDir()})
	store.start(t)
	analyze := newService(t, binDir, "analyze", []string{
		"DATA_DIR=" + t.TempDir(),
		"STORE_URL=" + store.url,
	})
	analyze.start(t)
	gateway := newService(t, binDir, "gateway", []string{
		"STORE_URL=" + store.url,
		"ANALYZE_URL=" + analyze.url,
	})
	gateway.start(t)
	api := httpAPI{url: gateway.url, client: &http.Client{Timeout: 10 * time.Second}}
	storeAPI := httpAPI{url: store.url, client: api.client}
	t.Cleanup(api.client.CloseIdleConnections)

	t.Run("SubmissionReportsAndHTML", func(t *testing.T) {
		const assignment = "hw3-demo"
		const student = "Иван <b>Тест</b>"
		project := zipProject(t, map[string]string{
			"project/CMakeLists.txt": "cmake_minimum_required(VERSION 3.20)\nproject(Demo)\nadd_executable(demo main.cpp)\n",
			"project/main.cpp":       source,
		})
		passed := api.submitReport(t, student, assignment, "project.zip", project)
		checkReport(t, passed, student, assignment, "project.zip", "passed", true)
		failed := api.submitReport(t, student, assignment, "readme.zip",
			zipProject(t, map[string]string{"README.md": "# Project\n"}))
		checkReport(t, failed, student, assignment, "readme.zip", "failed", false)
		if failed.SubmissionID == passed.SubmissionID || failed.ArtifactID == passed.ArtifactID {
			t.Fatalf("separate attempts share an ID: %#v and %#v", passed, failed)
		}

		var fetched report
		api.getJSON(t, "/submissions/"+passed.SubmissionID+"/report", http.StatusOK, &fetched)
		if fetched.SubmissionID != passed.SubmissionID || !fetched.Success {
			t.Fatalf("report returned for successful submission: %#v", fetched)
		}

		var listing summary
		api.getJSON(t, "/assignments/"+assignment+"/reports", http.StatusOK, &listing)
		if listing.AssignmentID != assignment || len(listing.Reports) != 2 {
			t.Fatalf("assignment summary: %#v", listing)
		}
		reportIDs := map[string]string{}
		for _, item := range listing.Reports {
			reportIDs[item.SubmissionID] = item.Status
		}
		if reportIDs[passed.SubmissionID] != "passed" || reportIDs[failed.SubmissionID] != "failed" {
			t.Fatalf("assignment reports: %#v", listing.Reports)
		}

		body, contentType := api.request(t, http.MethodGet, "/assignments/"+assignment+"/view", "", nil, http.StatusOK)
		page := string(body)
		if contentType != "text/html" || !strings.Contains(page, html.EscapeString(student)) ||
			strings.Contains(page, student) || !strings.Contains(page, "project.zip") || !strings.Contains(page, "readme.zip") {
			t.Fatalf("report cards or escaped student name missing: %s %s", contentType, page)
		}
	})

	t.Run("EmptyAssignment", func(t *testing.T) {
		var listing summary
		api.getJSON(t, "/assignments/unused/reports", http.StatusOK, &listing)
		if listing.AssignmentID != "unused" || listing.Reports == nil || len(listing.Reports) != 0 {
			t.Fatalf("empty assignment summary: %#v", listing)
		}
	})

	t.Run("EmptyFile", func(t *testing.T) {
		item := api.submitReport(t, "Student", "empty-file", "main.cpp", nil)
		checkReport(t, item, "Student", "empty-file", "main.cpp", "failed", false)
	})

	t.Run("InvalidMetadataAndUnknownReport", func(t *testing.T) {
		api.submitError(t, " ", "hw3", "main.cpp", []byte(source), http.StatusBadRequest, false)
		api.submitError(t, strings.Repeat("a", 201), "hw3", "main.cpp", []byte(source), http.StatusBadRequest, false)
		api.submitError(t, "Student", "bad assignment", "main.cpp", []byte(source), http.StatusBadRequest, false)
		api.submitError(t, "Student", "hw3", "", nil, http.StatusBadRequest, false)
		var unknown errorResponse
		api.getJSON(t, "/submissions/94f4d0d11f6b479cbbeb0d71ba714c56/report", http.StatusNotFound, &unknown)
		checkError(t, unknown, false)
	})

	t.Run("FileSizeLimit", func(t *testing.T) {
		oversized := make([]byte, (10<<20)+1)
		api.submitError(t, "Student", "too-big", "main.cpp", oversized, http.StatusRequestEntityTooLarge, false)
	})

	t.Run("StoreUnavailable", func(t *testing.T) {
		completed := api.submitReport(t, "Student", "store-offline", "main.cpp", []byte(source))
		store.stop()
		t.Cleanup(func() { store.start(t) })
		api.submitError(t, "Student", "store-offline", "main.cpp", []byte(source), http.StatusServiceUnavailable, false)

		var retried report
		body, contentType := api.request(t, http.MethodPost, "/submissions/"+completed.SubmissionID+"/retry", "", nil, http.StatusOK)
		decodeJSON(t, body, contentType, &retried)
		if !reflect.DeepEqual(retried, completed) {
			t.Fatalf("retried report changed while Store is down: %#v", retried)
		}

		var unknown errorResponse
		body, contentType = api.request(t, http.MethodPost, "/submissions/94f4d0d11f6b479cbbeb0d71ba714c56/retry", "", nil, http.StatusServiceUnavailable)
		decodeJSON(t, body, contentType, &unknown)
		if unknown.Error.Code != "store_unavailable" {
			t.Fatalf("retry without a report while Store is down: %#v", unknown)
		}
	})

	t.Run("AnalyzeUnavailable", func(t *testing.T) {
		analyze.stop()
		t.Cleanup(func() { analyze.start(t) })
		response := api.submitError(t, "Student", "analyze-offline", "main.cpp", []byte(source), http.StatusServiceUnavailable, true)
		storeAPI.checkArtifact(t, response.Error.ArtifactID, source)
	})

	t.Run("PendingSubmissionsSurviveAnalyzeOutage", func(t *testing.T) {
		checkPendingSubmissionRecovery(t, api, store, analyze)
	})

	t.Run("Persistence", func(t *testing.T) {
		item := api.submitReport(t, "Student", "persist", "main.cpp", []byte(source))
		checkReport(t, item, "Student", "persist", "main.cpp", "passed", true)

		gateway.stop()
		analyze.stop()
		store.stop()
		store.start(t)
		analyze.start(t)
		gateway.start(t)

		var fetched report
		api.getJSON(t, "/submissions/"+item.SubmissionID+"/report", http.StatusOK, &fetched)
		checkReport(t, fetched, "Student", "persist", "main.cpp", "passed", true)
		if fetched.ArtifactID != item.ArtifactID || fetched.SubmissionID != item.SubmissionID ||
			!fetched.CreatedAt.Equal(item.CreatedAt) || !fetched.CheckedAt.Equal(item.CheckedAt) {
			t.Fatalf("report identity changed after restart: %#v and %#v", item, fetched)
		}
		storeAPI.checkArtifact(t, item.ArtifactID, source)
	})
}

func checkReport(t *testing.T, item report, student, assignment, filename, status string, success bool) {
	t.Helper()
	if item.SubmissionID == "" || item.ArtifactID == "" || item.Student != student ||
		item.AssignmentID != assignment || item.Filename != filename || item.Status != status ||
		item.Success != success || item.CreatedAt.IsZero() || item.CheckedAt.Before(item.CreatedAt) ||
		len(item.Details) == 0 || strings.TrimSpace(item.Details[0]) == "" {
		t.Fatalf("unexpected report: %#v", item)
	}
}

func checkError(t *testing.T, response errorResponse, hasArtifact bool) {
	t.Helper()
	if strings.TrimSpace(response.Error.Code) == "" || strings.TrimSpace(response.Error.Message) == "" ||
		(response.Error.ArtifactID != "") != hasArtifact {
		t.Fatalf("unexpected API error: %#v", response.Error)
	}
}

type httpAPI struct {
	url    string
	client *http.Client
}

func (api httpAPI) submitReport(t *testing.T, student, assignment, filename string, data []byte) report {
	t.Helper()
	var item report
	api.submit(t, student, assignment, filename, data, http.StatusCreated, &item)
	return item
}

func (api httpAPI) submitError(t *testing.T, student, assignment, filename string, data []byte, status int, hasArtifact bool) errorResponse {
	t.Helper()
	var response errorResponse
	api.submit(t, student, assignment, filename, data, status, &response)
	checkError(t, response, hasArtifact)
	return response
}

func (api httpAPI) submit(t *testing.T, student, assignment, filename string, data []byte, status int, result any) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if err := writer.WriteField("student", student); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("assignment_id", assignment); err != nil {
		t.Fatal(err)
	}
	if filename != "" {
		file, err := writer.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	payload, contentType := api.request(t, http.MethodPost, "/submissions", writer.FormDataContentType(), &body, status)
	decodeJSON(t, payload, contentType, result)
}

func (api httpAPI) checkArtifact(t *testing.T, id, expected string) {
	t.Helper()
	payload, _ := api.request(t, http.MethodGet, "/artifacts/"+id, "", nil, http.StatusOK)
	if string(payload) != expected {
		t.Fatalf("artifact %s contains %q, want %q", id, payload, expected)
	}
}

func (api httpAPI) getJSON(t *testing.T, path string, status int, result any) {
	t.Helper()
	payload, contentType := api.request(t, http.MethodGet, path, "", nil, status)
	decodeJSON(t, payload, contentType, result)
}

func (api httpAPI) request(t *testing.T, method, path, contentType string, data io.Reader, status int) ([]byte, string) {
	t.Helper()
	request, err := http.NewRequest(method, api.url+path, data)
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := api.client.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != status {
		t.Fatalf("%s %s: got HTTP %d, want %d\n%s", method, path, response.StatusCode, status, payload)
	}
	mediaType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	return payload, mediaType
}

func decodeJSON(t *testing.T, payload []byte, contentType string, result any) {
	t.Helper()
	if contentType != "application/json" {
		t.Fatalf("expected JSON, got %q: %s", contentType, payload)
	}
	if err := json.Unmarshal(payload, result); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, payload)
	}
}

func zipProject(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var body bytes.Buffer
	writer := zip.NewWriter(&body)
	for name, content := range files {
		file, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(file, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes()
}

type service struct {
	binary string
	url    string
	env    []string
	logs   string
	cmd    *exec.Cmd
	done   chan error
}

func newService(t *testing.T, binDir, name string, env []string) *service {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve a local port for %s: %v", name, err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(binDir, name)
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	process := &service{
		binary: binary,
		url:    "http://" + address,
		env:    append(env, "ADDR="+address),
		logs:   filepath.Join(t.TempDir(), name+".log"),
	}
	t.Cleanup(process.stop)
	return process
}

func (process *service) start(t *testing.T) {
	t.Helper()
	logfile, err := os.OpenFile(process.logs, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer logfile.Close()
	cmd := exec.Command(process.binary)
	cmd.Env = append(os.Environ(), process.env...)
	cmd.Stdout = logfile
	cmd.Stderr = logfile
	if err := cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", process.binary, err)
	}
	done := make(chan error, 1)
	process.cmd, process.done = cmd, done
	go func() { done <- cmd.Wait() }()

	client := &http.Client{Timeout: 200 * time.Millisecond}
	defer client.CloseIdleConnections()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			process.cmd, process.done = nil, nil
			output, _ := os.ReadFile(process.logs)
			t.Fatalf("%s exited: %v\n%s", process.binary, err, output)
		default:
		}
		response, err := client.Get(process.url + "/healthz")
		if err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	output, _ := os.ReadFile(process.logs)
	t.Fatalf("%s did not become ready at %s\n%s", process.binary, process.url, output)
}

func (process *service) stop() {
	if process.cmd == nil {
		return
	}
	_ = process.cmd.Process.Kill()
	<-process.done
	process.cmd, process.done = nil, nil
}
