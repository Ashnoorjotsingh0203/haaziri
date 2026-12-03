package faceutil

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"

	"haaziri/salary_system/backend-go/internal/models"
)

const (
	// MinEmbeddingDim is the minimum accepted face embedding vector length.
	MinEmbeddingDim = 128
	// MaxEmbeddingDim is the maximum accepted face embedding vector length.
	MaxEmbeddingDim = 2048
	// MaxThumbBytes is the maximum allowed byte length for an enrollment thumbnail data URL.
	MaxThumbBytes = 32 * 1024
	// DefaultMatchThreshold is the default minimum cosine similarity score for a face match.
	DefaultMatchThreshold = 0.58
	// DefaultMatchMargin is the default minimum gap between best and second-best scores.
	DefaultMatchMargin = 0.05

	thumbJPEGPrefix = "data:image/jpeg;base64,"
	minNormEps      = 1e-9
)

// MatchOutcome holds the result of matching a query embedding against enrolled worker records.
type MatchOutcome struct {
	Matched bool
	Reason  string
	Record  *models.WorkerFaceRecord
	Score   float64
}

// NormalizeEmbedding validates vector bounds, finiteness, and norm, returning an L2-unit vector.
func NormalizeEmbedding(raw []float64) ([]float64, error) {
	if len(raw) < MinEmbeddingDim || len(raw) > MaxEmbeddingDim {
		return nil, fmt.Errorf("embedding dimension %d must be between %d and %d", len(raw), MinEmbeddingDim, MaxEmbeddingDim)
	}
	var sumSq float64
	for _, v := range raw {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, errors.New("embedding contains non-finite value")
		}
		sumSq += v * v
	}
	norm := math.Sqrt(sumSq)
	if math.IsNaN(norm) || math.IsInf(norm, 0) || norm <= minNormEps {
		return nil, errors.New("embedding norm must be positive and finite")
	}
	out := make([]float64, len(raw))
	for i, v := range raw {
		out[i] = v / norm
	}
	return out, nil
}

// CosineSimilarity computes the clamped [-1, 1] cosine similarity between two embeddings.
func CosineSimilarity(a, b []float64) (float64, error) {
	if len(a) != len(b) {
		return 0, fmt.Errorf("embedding dimension mismatch: %d vs %d", len(a), len(b))
	}
	na, err := NormalizeEmbedding(a)
	if err != nil {
		return 0, err
	}
	nb, err := NormalizeEmbedding(b)
	if err != nil {
		return 0, err
	}
	return dotProduct(na, nb), nil
}

func dotProduct(a, b []float64) float64 {
	var sum float64
	for i := range a {
		sum += a[i] * b[i]
	}
	if sum > 1.0 {
		return 1.0
	}
	if sum < -1.0 {
		return -1.0
	}
	return sum
}

// ValidateThumbDataURL ensures an enrollment thumbnail is empty or a <= 32 KB JPEG data URL.
func ValidateThumbDataURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if !strings.HasPrefix(trimmed, thumbJPEGPrefix) {
		return "", errors.New("face thumbnail must be a JPEG data URL")
	}
	if len(trimmed) > MaxThumbBytes {
		return "", fmt.Errorf("face thumbnail exceeds maximum size of %d bytes", MaxThumbBytes)
	}
	return trimmed, nil
}

// MatchThresholdsFromEnv reads FACE_MATCH_THRESHOLD and FACE_MATCH_MARGIN with safe defaults.
func MatchThresholdsFromEnv() (threshold, margin float64) {
	threshold = DefaultMatchThreshold
	margin = DefaultMatchMargin

	if raw := strings.TrimSpace(os.Getenv("FACE_MATCH_THRESHOLD")); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 && v < 1 {
			threshold = v
		}
	}
	if raw := strings.TrimSpace(os.Getenv("FACE_MATCH_MARGIN")); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v < 0.5 {
			margin = v
		}
	}
	return threshold, margin
}

// MatchCandidates compares a query embedding against enrolled worker face records using threshold and margin rules.
func MatchCandidates(query []float64, records []models.WorkerFaceRecord, threshold, margin float64) MatchOutcome {
	hasValidEnrolled := false
	for _, rec := range records {
		if len(rec.FaceEmbedding) == 0 {
			continue
		}
		if _, err := NormalizeEmbedding(rec.FaceEmbedding); err == nil {
			hasValidEnrolled = true
			break
		}
	}
	if !hasValidEnrolled {
		return MatchOutcome{Matched: false, Reason: "NO_ENROLLED_FACES"}
	}

	qNorm, err := NormalizeEmbedding(query)
	if err != nil {
		return MatchOutcome{Matched: false, Reason: "NO_MATCH"}
	}

	bestIdx := -1
	bestScore := -2.0
	secondBestScore := -2.0
	validDimCount := 0

	for i := range records {
		emb := records[i].FaceEmbedding
		if len(emb) == 0 || len(emb) != len(qNorm) {
			continue
		}
		recNorm, err := NormalizeEmbedding(emb)
		if err != nil {
			continue
		}
		score := dotProduct(qNorm, recNorm)
		validDimCount++
		if validDimCount == 1 || score > bestScore {
			if validDimCount > 1 {
				secondBestScore = bestScore
			}
			bestScore = score
			bestIdx = i
		} else if validDimCount == 2 || score > secondBestScore {
			secondBestScore = score
		}
	}

	if validDimCount == 0 || bestIdx < 0 {
		return MatchOutcome{Matched: false, Reason: "NO_MATCH"}
	}
	if bestScore < threshold {
		return MatchOutcome{Matched: false, Reason: "NO_MATCH", Score: bestScore}
	}
	if validDimCount >= 2 && (bestScore-secondBestScore) < margin {
		return MatchOutcome{Matched: false, Reason: "AMBIGUOUS_MATCH", Score: bestScore}
	}

	matched := records[bestIdx]
	return MatchOutcome{
		Matched: true,
		Record:  &matched,
		Score:   bestScore,
	}
}
