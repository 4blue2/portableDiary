package vault

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const iso = "2006-01-02"

var errBadDate = errors.New("that is not a valid date")

// ValidDate accepts real calendar days from 1900 to 2999, as YYYY-MM-DD.
func ValidDate(s string) bool {
	t, err := time.Parse(iso, s)
	return err == nil && len(s) == 10 && t.Year() >= 1900 && t.Year() <= 2999
}

var (
	reYear   = regexp.MustCompile(`^(\d{4})$`)
	reMonth  = regexp.MustCompile(`^(\d{4})[-/.](\d{1,2})$`)
	reMonth2 = regexp.MustCompile(`^(\d{1,2})[-/.](\d{4})$`)
	reDay    = regexp.MustCompile(`^(\d{4})[-/.](\d{1,2})[-/.](\d{1,2})$`)
	reDay2   = regexp.MustCompile(`^(\d{1,2})[-/.](\d{1,2})[-/.](\d{4})$`)
	reNamed  = regexp.MustCompile(`^(?:(\d{1,2})\s+)?([a-z]{3,9})(?:\s+(\d{4}))?$`)
	months   = []string{"january", "february", "march", "april", "may", "june", "july", "august", "september", "october", "november", "december"}
)

// ParseDates understands a day, a month, a year, or a range ("2026-01..2026-03"),
// and returns the first and last day it covers.
func ParseDates(in string, today time.Time) (from, to string, err error) {
	in = strings.ToLower(strings.TrimSpace(in))
	if in == "" {
		return "", "", nil
	}
	for _, sep := range []string{"..", " to "} {
		if a, b, ok := strings.Cut(in, sep); ok {
			if strings.TrimSpace(a) != "" {
				if from, _, err = ParseDates(a, today); err != nil {
					return "", "", err
				}
			}
			if strings.TrimSpace(b) != "" {
				if _, to, err = ParseDates(b, today); err != nil {
					return "", "", err
				}
			}
			if from != "" && to != "" && from > to {
				return "", "", errors.New("the first date is later than the second one")
			}
			return from, to, nil
		}
	}
	n := func(s string) int { i, _ := strconv.Atoi(s); return i }
	day := func(y, m, d int) (string, string, error) {
		s := fmt.Sprintf("%04d-%02d-%02d", y, m, d)
		if !ValidDate(s) {
			return "", "", errBadDate
		}
		return s, s, nil
	}
	month := func(y, m int) (string, string, error) {
		if m < 1 || m > 12 || y < 1900 || y > 2999 {
			return "", "", errBadDate
		}
		t := time.Date(y, time.Month(m), 1, 0, 0, 0, 0, time.UTC)
		return t.Format(iso), t.AddDate(0, 1, -1).Format(iso), nil
	}
	switch in {
	case "today":
		s := today.Format(iso)
		return s, s, nil
	case "yesterday":
		s := today.AddDate(0, 0, -1).Format(iso)
		return s, s, nil
	case "this month":
		return month(today.Year(), int(today.Month()))
	case "last month":
		t := time.Date(today.Year(), today.Month()-1, 1, 0, 0, 0, 0, time.UTC)
		return month(t.Year(), int(t.Month()))
	case "this year", "last year":
		y := today.Year()
		if in == "last year" {
			y--
		}
		return fmt.Sprintf("%04d-01-01", y), fmt.Sprintf("%04d-12-31", y), nil
	}
	if m := reDay.FindStringSubmatch(in); m != nil {
		return day(n(m[1]), n(m[2]), n(m[3]))
	}
	if m := reDay2.FindStringSubmatch(in); m != nil {
		return day(n(m[3]), n(m[2]), n(m[1])) // day first
	}
	if m := reMonth.FindStringSubmatch(in); m != nil {
		return month(n(m[1]), n(m[2]))
	}
	if m := reMonth2.FindStringSubmatch(in); m != nil {
		return month(n(m[2]), n(m[1]))
	}
	if m := reYear.FindStringSubmatch(in); m != nil && n(m[1]) >= 1900 && n(m[1]) <= 2999 {
		return m[1] + "-01-01", m[1] + "-12-31", nil
	}
	if m := reNamed.FindStringSubmatch(in); m != nil {
		for i, name := range months {
			if strings.HasPrefix(name, m[2]) {
				y := today.Year()
				if m[3] != "" {
					y = n(m[3])
				}
				if m[1] != "" {
					return day(y, i+1, n(m[1]))
				}
				return month(y, i+1)
			}
		}
	}
	return "", "", errors.New("write a date like 2026, 2026-12, 24/12/2026, dec 2026, or 2026-01..2026-03")
}
