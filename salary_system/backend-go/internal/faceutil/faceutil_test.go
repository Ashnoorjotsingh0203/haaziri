package faceutil

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"haaziri/salary_system/backend-go/internal/models"
)

func unitBasis(dim, idx int) []float64 {
	v := make([]float64, dim)
	v[idx] = 1.0
	return v
}

func TestNormalizeAndValidation(t *testing.T) {
	if _, err := NormalizeEmbedding(make([]float64, 64)); err == nil {
		t.Fatal("expected error for dimension < 128")
	}
	if _, err := NormalizeEmbedding(make([]float64, 2049)); err == nil {
		t.Fatal("expected error for dimension > 2048")
	}
	if _, err := NormalizeEmbedding(make([]float64, 128)); err == nil {
		t.Fatal("expected error for zero vector")
	}
	bad := unitBasis(128, 0)
	bad[1] = math.NaN()
	if _, err := NormalizeEmbedding(bad); err == nil {
		t.Fatal("expected error for NaN")
	}
	bad[1] = math.Inf(1)
	if _, err := NormalizeEmbedding(bad); err == nil {
		t.Fatal("expected error for Inf")
	}

	raw := make([]float64, 128)
	raw[0] = 3
	raw[1] = 4
	norm, err := NormalizeEmbedding(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if math.Abs(norm[0]-0.6) > 1e-9 || math.Abs(norm[1]-0.8) > 1e-9 {
		t.Fatalf("unexpected normalized values: %v %v", norm[0], norm[1])
	}
}

func TestCosineSimilarity(t *testing.T) {
	a := make([]float64, 128)
	a[0] = 3
	a[1] = 4
	b := make([]float64, 128)
	b[0] = 6
	b[1] = 8
	sim, err := CosineSimilarity(a, b)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if math.Abs(sim-1.0) > 1e-9 {
		t.Fatalf("expected 1.0 similarity for collinear vectors, got %v", sim)
	}

	neg := make([]float64, 128)
	neg[0] = -3
	neg[1] = -4
	simNeg, err := CosineSimilarity(a, neg)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if math.Abs(simNeg-(-1.0)) > 1e-9 {
		t.Fatalf("expected -1.0 similarity for opposite vectors, got %v", simNeg)
	}

	if _, err := CosineSimilarity(unitBasis(128, 0), unitBasis(256, 0)); err == nil {
		t.Fatal("expected error for mismatched dimensions")
	}
	if _, err := CosineSimilarity(make([]float64, 128), unitBasis(128, 0)); err == nil {
		t.Fatal("expected error for zero vector")
	}
}

func TestValidateThumbDataURL(t *testing.T) {
	if got, err := ValidateThumbDataURL(""); err != nil || got != "" {
		t.Fatalf("empty thumb should pass, got %q err=%v", got, err)
	}
	if _, err := ValidateThumbDataURL("data:image/png;base64,AAAA"); err == nil {
		t.Fatal("expected non-JPEG thumb rejection")
	}
	oversized := "data:image/jpeg;base64," + strings.Repeat("A", 33*1024)
	if _, err := ValidateThumbDataURL(oversized); err == nil {
		t.Fatal("expected >32KB thumb rejection")
	}
	ok := "data:image/jpeg;base64,/9j/4AAQ"
	if got, err := ValidateThumbDataURL(ok); err != nil || got != ok {
		t.Fatalf("valid JPEG thumb failed: %q %v", got, err)
	}
}

func TestMatchThresholdsFromEnv(t *testing.T) {
	t.Setenv("FACE_MATCH_THRESHOLD", "")
	t.Setenv("FACE_MATCH_MARGIN", "")
	th, mg := MatchThresholdsFromEnv()
	if th != 0.58 || mg != 0.05 {
		t.Fatalf("expected default thresholds (0.58, 0.05), got (%v, %v)", th, mg)
	}

	t.Setenv("FACE_MATCH_THRESHOLD", "0.72")
	t.Setenv("FACE_MATCH_MARGIN", "0.10")
	th, mg = MatchThresholdsFromEnv()
	if th != 0.72 || mg != 0.10 {
		t.Fatalf("expected env thresholds (0.72, 0.10), got (%v, %v)", th, mg)
	}

	t.Setenv("FACE_MATCH_THRESHOLD", "1.5")
	t.Setenv("FACE_MATCH_MARGIN", "-0.1")
	th, mg = MatchThresholdsFromEnv()
	if th != 0.58 || mg != 0.05 {
		t.Fatalf("out-of-bounds env vars should fall back to defaults, got (%v, %v)", th, mg)
	}
}

func TestMatchCandidates(t *testing.T) {
	w1 := unitBasis(128, 0)
	w2 := unitBasis(128, 1)
	records := []models.WorkerFaceRecord{
		{WorkerID: "101", Name: "Ramesh", FaceEmbedding: w1},
		{WorkerID: "102", Name: "Suresh", FaceEmbedding: w2},
	}

	// Empty enrolled list
	if res := MatchCandidates(w1, nil, 0.58, 0.05); res.Matched || res.Reason != "NO_ENROLLED_FACES" {
		t.Fatalf("expected NO_ENROLLED_FACES, got %+v", res)
	}

	// Strong clear match
	q := make([]float64, 128)
	q[0], q[1] = 0.95, 0.2
	if res := MatchCandidates(q, records, 0.58, 0.05); !res.Matched || res.Record.WorkerID != "101" {
		t.Fatalf("expected worker 101 match, got %+v", res)
	}

	// Ambiguous match (within 0.05 margin)
	amb := make([]float64, 128)
	amb[0], amb[1] = 0.72, 0.69
	if res := MatchCandidates(amb, records, 0.58, 0.05); res.Matched || res.Reason != "AMBIGUOUS_MATCH" {
		t.Fatalf("expected AMBIGUOUS_MATCH, got %+v", res)
	}

	// Below threshold
	qLow := unitBasis(128, 2)
	if res := MatchCandidates(qLow, records, 0.58, 0.05); res.Matched || res.Reason != "NO_MATCH" {
		t.Fatalf("expected NO_MATCH, got %+v", res)
	}

	// Dimension mismatch skipped safely
	if res := MatchCandidates(unitBasis(512, 0), records, 0.58, 0.05); res.Matched || res.Reason != "NO_MATCH" {
		t.Fatalf("expected NO_MATCH on dim mismatch, got %+v", res)
	}
}

func TestWorkerProfileFaceThumbHiddenInJSON(t *testing.T) {
	wp := models.WorkerProfile{
		WorkerID:       "101",
		Name:           "Ramesh",
		HasFace:        true,
		FaceEnrolledAt: "2026-12-03T07:00:00Z",
		FaceThumb:      "data:image/jpeg;base64,/9j/4AAQ",
	}
	b, err := json.Marshal(wp)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	s := string(b)
	if strings.Contains(s, "face_thumb") || strings.Contains(s, "/9j/4AAQ") {
		t.Fatalf("FaceThumb leaked into JSON: %s", s)
	}
	if !strings.Contains(s, `"has_face":true`) {
		t.Fatalf("expected has_face in JSON: %s", s)
	}
}
