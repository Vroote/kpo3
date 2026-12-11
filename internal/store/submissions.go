package store

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"vyshbuild/internal/api"
	"vyshbuild/internal/files"
)

const (
	artifactFileName = "artifact"
	metadataFileName = "submission.json"
	reportFileName   = "report.json"
	maxMetadataBytes = 4096
)

var errReportConflict = errors.New("a different report has already been saved")

func parseMetadata(headers []string, id string) (api.BuildRequest, bool) {
	var metadata api.BuildRequest
	if len(headers) != 1 || len(headers[0]) > base64.StdEncoding.EncodedLen(maxMetadataBytes) {
		return metadata, false
	}
	decoded, err := base64.StdEncoding.DecodeString(headers[0])
	if err != nil || len(decoded) > maxMetadataBytes ||
		json.Unmarshal(decoded, &metadata) != nil || metadata.ArtifactID != "" {
		return metadata, false
	}
	metadata.ArtifactID = id
	metadata.CreatedAt = metadata.CreatedAt.UTC()
	return metadata, metadata.Valid()
}

func (service handler) publishSubmission(metadata api.BuildRequest, contents io.Reader) error {
	staging, err := os.MkdirTemp(service.directory, ".pending-submission-*")
	if err != nil {
		return fmt.Errorf("create submission directory: %w", err)
	}
	defer os.RemoveAll(staging)

	if err := files.Publish(filepath.Join(staging, artifactFileName), contents); err != nil {
		return err
	}
	if err := publishJSON(filepath.Join(staging, metadataFileName), metadata); err != nil {
		return err
	}
	return os.Rename(staging, filepath.Join(service.directory, metadata.ArtifactID))
}

func (service handler) openArtifact(id string) (*os.File, error) {
	location := filepath.Join(service.directory, id)
	entry, err := os.Stat(location)
	if err != nil {
		return nil, err
	}
	if entry.IsDir() {
		location = filepath.Join(location, artifactFileName)
	}
	return os.Open(location)
}

func (service handler) readMetadata(id string) (api.BuildRequest, error) {
	var metadata api.BuildRequest
	location := filepath.Join(service.directory, id)
	entry, err := os.Stat(location)
	if err != nil {
		return metadata, err
	}
	if !entry.IsDir() {
		return metadata, os.ErrNotExist
	}

	content, err := os.ReadFile(filepath.Join(location, metadataFileName))
	if err != nil {
		return metadata, fmt.Errorf("read metadata of submission %s: %v", id, err)
	}
	if err := json.Unmarshal(content, &metadata); err != nil {
		return metadata, err
	}
	if metadata.ArtifactID != id || !metadata.Valid() {
		return metadata, fmt.Errorf("invalid stored metadata of submission %s", id)
	}
	return metadata, nil
}

func (service handler) readReport(metadata api.BuildRequest) (*api.Report, error) {
	path := filepath.Join(service.directory, metadata.ArtifactID, reportFileName)
	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	report, err := decodeReport(bytes.NewReader(content))
	if err != nil {
		return nil, err
	}
	if !metadata.Same(report.BuildRequest) {
		return nil, fmt.Errorf("stored report metadata does not match submission %s", metadata.ArtifactID)
	}
	return &report, nil
}

func (service handler) publishReport(metadata api.BuildRequest, report api.Report) error {
	path := filepath.Join(service.directory, metadata.ArtifactID, reportFileName)
	err := publishJSON(path, report)
	if !errors.Is(err, os.ErrExist) {
		return err
	}
	existing, err := service.readReport(metadata)
	if err != nil {
		return err
	}
	if existing == nil {
		return errors.New("published report is missing")
	}
	if !sameReport(*existing, report) {
		return errReportConflict
	}
	return nil
}

func publishJSON(path string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return files.Publish(path, bytes.NewReader(encoded))
}

func decodeReport(contents io.Reader) (api.Report, error) {
	var input api.ReportResponse
	if err := api.DecodeJSON(contents, &input); err != nil {
		return api.Report{}, err
	}
	report, valid := input.Validated()
	if !valid {
		return api.Report{}, errors.New("missing or invalid report fields")
	}
	return report, nil
}

func sameReport(left, right api.Report) bool {
	return left.SubmissionID == right.SubmissionID && left.BuildRequest.Same(right.BuildRequest) &&
		left.CheckedAt.Equal(right.CheckedAt) && left.Status == right.Status &&
		left.Success == right.Success && slices.Equal(left.Details, right.Details)
}
