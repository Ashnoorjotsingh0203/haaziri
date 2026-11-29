package parser

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/ledongthuc/pdf"

	"haaziri/salary_system/backend-go/internal/models"
)

// EmployeeGroup represents one employee's parsed attendance entries from a log file.
type EmployeeGroup struct {
	Name    string
	Punches []models.PunchEntry
}

var (
	datePatterns = []*regexp.Regexp{
		regexp.MustCompile(`\b(\d{4}[-/.]\d{1,2}[-/.]\d{1,2})\b`),
		regexp.MustCompile(`\b(\d{1,2}[-/.]\d{1,2}[-/.]\d{4})\b`),
	}
	timePattern       = regexp.MustCompile(`(\b\d{1,2}:\d{2}(?::\d{2})?(?:\s*[AaPp][Mm])?\b|—|-)`)
	explicitNameRegex = regexp.MustCompile(`(?i)^(?:emp(?:loyee)?\s*name|worker\s*name|name|worker|employee)\s*[:=-]\s*([A-Za-z\p{Devanagari}.\s]+?)(?:\s*\||$)`)
	nextDayRegex      = regexp.MustCompile(`(?i)next\s*day|\+1`)
	ignoreNameWords   = []string{"attendance", "sheet", "date", "entry", "exit", "shift", "total", "s.no", "month", "page", "legend"}
)

// ExtractTextFromPDF extracts plain text from an uploaded attendance PDF byte slice.
func ExtractTextFromPDF(pdfBytes []byte) (string, error) {
	r, err := pdf.NewReader(bytes.NewReader(pdfBytes), int64(len(pdfBytes)))
	if err != nil {
		return "", err
	}
	plain, err := r.GetPlainText()
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if _, err := io.Copy(&buf, plain); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// NormalizeDate converts common date string formats to "YYYY-MM-DD".
func NormalizeDate(raw string) (string, bool) {
	cleaned := strings.NewReplacer("/", "-", ".", "-").Replace(strings.TrimSpace(raw))
	layouts := []string{"2006-01-02", "02-01-2006", "2-1-2006", "2006-1-2", "01-02-2006", "1-2-2006"}
	for _, layout := range layouts {
		if dt, err := time.Parse(layout, cleaned); err == nil {
			return dt.Format("2006-01-02"), true
		}
	}
	return "", false
}

func hasAnyDigit(s string) bool {
	for _, r := range s {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// ParseMultiEmployee parses messy biometric exports, PDF text, or CSV/raw logs into employee groups.
func ParseMultiEmployee(text string) []EmployeeGroup {
	rawLines := strings.Split(strings.TrimSpace(text), "\n")
	lines := make([]string, 0, len(rawLines))
	for _, l := range rawLines {
		t := strings.TrimSpace(l)
		if t != "" {
			lines = append(lines, t)
		}
	}

	var employees []EmployeeGroup
	var currentName string
	var currentPunches []models.PunchEntry

	flush := func() {
		if len(currentPunches) == 0 {
			return
		}
		name := currentName
		if name == "" {
			name = fmt.Sprintf("Employee %d", len(employees)+1)
		}
		employees = append(employees, EmployeeGroup{
			Name:    name,
			Punches: currentPunches,
		})
		currentPunches = nil
	}

	for _, line := range lines {
		if m := explicitNameRegex.FindStringSubmatch(line); len(m) > 1 {
			extracted := strings.TrimSpace(m[1])
			if extracted != "" {
				flush()
				currentName = extracted
				continue
			}
		}

		var foundDate string
		var dateEndIdx int
		for _, dp := range datePatterns {
			if loc := dp.FindStringSubmatchIndex(line); len(loc) >= 4 {
				rawDate := line[loc[2]:loc[3]]
				if norm, ok := NormalizeDate(rawDate); ok {
					foundDate = norm
					dateEndIdx = loc[1]
					break
				}
			}
		}

		if foundDate == "" {
			lower := strings.ToLower(line)
			ignored := false
			for _, w := range ignoreNameWords {
				if strings.Contains(lower, w) {
					ignored = true
					break
				}
			}
			if len(strings.Fields(line)) <= 4 && !hasAnyDigit(line) && !ignored && len([]rune(line)) >= 3 {
				flush()
				currentName = line
			}
			continue
		}

		remainder := line[dateEndIdx:]
		times := timePattern.FindAllString(remainder, -1)

		entryStr := "—"
		exitStr := "—"
		if len(times) >= 2 {
			entryStr = times[0]
			exitStr = times[1]
		} else if len(times) == 1 {
			entryStr = times[0]
		}

		currentPunches = append(currentPunches, models.PunchEntry{
			DateStr:       foundDate,
			EntryTimeStr:  entryStr,
			ExitTimeStr:   exitStr,
			IsNextDayExit: nextDayRegex.MatchString(remainder),
		})
	}

	flush()
	return employees
}
