package api

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxArtifactBytes         = 10 << 20
	SubmissionMetadataHeader = "X-Submission-Metadata"
)

var (
	assignmentPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	identifierPattern = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

type Artifact struct {
	ArtifactID string `json:"artifact_id"`
}

type BuildRequest struct {
	ArtifactID   string    `json:"artifact_id"`
	Student      string    `json:"student"`
	AssignmentID string    `json:"assignment_id"`
	Filename     string    `json:"filename"`
	CreatedAt    time.Time `json:"created_at"`
}

func (request BuildRequest) Valid() bool {
	return ValidID(request.ArtifactID) && ValidStudent(request.Student) &&
		ValidAssignment(request.AssignmentID) && ValidFilename(request.Filename) &&
		!request.CreatedAt.IsZero()
}

func (request BuildRequest) Same(other BuildRequest) bool {
	return request.ArtifactID == other.ArtifactID && request.Student == other.Student &&
		request.AssignmentID == other.AssignmentID && request.Filename == other.Filename &&
		request.CreatedAt.Equal(other.CreatedAt)
}

type Report struct {
	SubmissionID string `json:"submission_id"`
	BuildRequest
	CheckedAt time.Time `json:"checked_at"`
	Status    string    `json:"status"`
	Success   bool      `json:"success"`
	Details   []string  `json:"details"`
}

type SubmissionRecord struct {
	BuildRequest
	Report *Report `json:"report,omitempty"`
}

type StoredSubmissions struct {
	AssignmentID string             `json:"assignment_id"`
	Submissions  []SubmissionRecord `json:"submissions"`
}

type Summary struct {
	AssignmentID string   `json:"assignment_id"`
	Reports      []Report `json:"reports"`
}

func ValidID(value string) bool {
	return identifierPattern.MatchString(value)
}

func ValidAssignment(value string) bool {
	return assignmentPattern.MatchString(value)
}

func ValidStudent(value string) bool {
	return utf8.ValidString(value) && strings.TrimSpace(value) != "" && len(value) <= 200 &&
		strings.IndexFunc(value, unicode.IsControl) < 0
}

func ValidFilename(value string) bool {
	return utf8.ValidString(value) && strings.TrimSpace(value) != "" && len(value) <= 255 &&
		value != "." && value != ".." && !strings.ContainsAny(value, `/\`) &&
		strings.IndexFunc(value, unicode.IsControl) < 0
}
