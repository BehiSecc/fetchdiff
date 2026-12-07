package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"

	"github.com/BehiSecc/fetchdiff/internal/model"
	"golang.org/x/net/publicsuffix"
	"golang.org/x/term"
)

const (
	ansiReset       = "\x1b[0m"
	ansiBoldCyan    = "\x1b[1;36m"
	ansiBrightWhite = "\x1b[1;97m"
	ansiBlue        = "\x1b[94m"
	ansiYellow      = "\x1b[33m"
	ansiGreen       = "\x1b[32m"
	ansiRed         = "\x1b[31m"
	ansiDim         = "\x1b[2m"
)

type palette struct {
	enabled bool
}

const (
	// sourceMarker separates a source's host from its file name, and
	// sourcePathElided ends a host whose file name did not fit.
	sourceMarker     = "/…/"
	sourcePathElided = "/…"
	maxSourceWidth   = 44
	minSourceWidth   = 16
	minNameWidth     = 16
	// minSourceFileWidth is the least file-name room worth showing, and
	// minShortHostWidth the least a host may shrink to make that room.
	minSourceFileWidth = 8
	minShortHostWidth  = 20
)

const (
	nameColumn   = 0
	healthColumn = 3
	sourceColumn = 4
)

type targetTableRow struct {
	name         string
	resourceType string
	every        string
	health       string
	source       compactURL
	failing      bool
}

// compactURL is a URL reduced to its registrable host and file name.
type compactURL struct {
	host string
	file string
}

func colorEnabled(out io.Writer) bool {
	if _, disabled := os.LookupEnv("NO_COLOR"); disabled {
		return false
	}
	if strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return false
	}
	file, ok := out.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func (p palette) paint(code, value string) string {
	if !p.enabled {
		return value
	}
	return code + value + ansiReset
}

// terminalWidth returns the column count of the terminal behind out, or 0
// when out is not a terminal or its size is unknown, meaning no width limit.
func terminalWidth(out io.Writer) int {
	file, ok := out.(*os.File)
	if !ok || !term.IsTerminal(int(file.Fd())) {
		return 0
	}
	width, _, err := term.GetSize(int(file.Fd()))
	if err != nil {
		return 0
	}
	return width
}

// renderTargetTable writes the target list. A positive maxWidth narrows the
// SOURCE column, then the NAME column, so rows do not wrap in the terminal.
func renderTargetTable(out io.Writer, targets []model.Target, colors bool, maxWidth int) {
	rows := make([]targetTableRow, 0, len(targets))
	for _, target := range targets {
		rows = append(rows, targetTableRow{
			name: target.Name, resourceType: shortResourceType(target.ResourceType),
			every: compactDuration(target.Every), health: tableHealth(target),
			source: compactSource(target.URL), failing: target.ConsecutiveFailures > 0,
		})
	}
	headers := []string{"NAME", "TYPE", "EVERY", "HEALTH", "SOURCE"}
	widths := []int{runeWidth(headers[0]), runeWidth(headers[1]), runeWidth(headers[2]), runeWidth(headers[3]), runeWidth(headers[4])}
	for _, row := range rows {
		for index, value := range []string{row.name, row.resourceType, row.every, row.health, row.source.String()} {
			if width := runeWidth(value); width > widths[index] {
				widths[index] = width
			}
		}
	}
	widths[sourceColumn] = max(min(widths[sourceColumn], maxSourceWidth), runeWidth(headers[sourceColumn]))
	fitTableWidths(widths, maxWidth)
	p := palette{enabled: colors}
	fmt.Fprintln(out, p.paint(ansiDim, tableBorder("┌", "┬", "┐", widths)))
	writeTableRow(out, p, headers, widths, -1, true)
	fmt.Fprintln(out, p.paint(ansiDim, tableBorder("├", "┼", "┤", widths)))
	for _, row := range rows {
		failingColumn := -1
		if row.failing {
			failingColumn = healthColumn
		}
		values := []string{truncateMiddle(row.name, widths[nameColumn]), row.resourceType, row.every, row.health, row.source.fit(widths[sourceColumn])}
		writeTableRow(out, p, values, widths, failingColumn, false)
	}
	fmt.Fprintln(out, p.paint(ansiDim, tableBorder("└", "┴", "┘", widths)))
}

// fitTableWidths shrinks the SOURCE column, then the NAME column, down to
// their minimum widths until the table fits maxWidth. Zero means no limit.
func fitTableWidths(widths []int, maxWidth int) {
	if maxWidth <= 0 {
		return
	}
	excess := tableWidth(widths) - maxWidth
	for _, column := range []struct{ index, minimum int }{{sourceColumn, minSourceWidth}, {nameColumn, minNameWidth}} {
		if excess <= 0 {
			return
		}
		if shrink := min(excess, widths[column.index]-column.minimum); shrink > 0 {
			widths[column.index] -= shrink
			excess -= shrink
		}
	}
}

func tableWidth(widths []int) int {
	total := 1
	for _, width := range widths {
		total += width + 3
	}
	return total
}

func writeTableRow(out io.Writer, p palette, values []string, widths []int, failingColumn int, header bool) {
	fmt.Fprint(out, p.paint(ansiDim, "│"))
	for index, value := range values {
		value = padRight(value, widths[index])
		code := ansiBrightWhite
		if header {
			code = ansiBoldCyan
		} else {
			switch index {
			case 1:
				code = ansiBlue
			case 2:
				code = ansiYellow
			case 3:
				code = ansiGreen
				if failingColumn == index {
					code = ansiRed
				}
			case 4:
				code = ansiDim
			}
		}
		fmt.Fprintf(out, " %s %s", p.paint(code, value), p.paint(ansiDim, "│"))
	}
	fmt.Fprintln(out)
}

func tableBorder(left, middle, right string, widths []int) string {
	parts := make([]string, len(widths))
	for index, width := range widths {
		parts[index] = strings.Repeat("─", width+2)
	}
	return left + strings.Join(parts, middle) + right
}

func renderTargetDetails(out io.Writer, target model.Target, colors bool) {
	p := palette{enabled: colors}
	fmt.Fprintf(out, "%s\n\n", p.paint(ansiBrightWhite, target.Name))
	writeDetail(out, p, "Health", p.paint(healthColor(target), detailHealth(target)))
	writeDetail(out, p, "Type", target.ResourceType)
	writeDetail(out, p, "Interval", compactDuration(target.Every))
	writeDetail(out, p, "URL", target.URL)
	if target.Note != "" {
		writeDetail(out, p, "Note", target.Note)
	}
	if target.EffectiveURL != "" && target.EffectiveURL != target.URL {
		writeDetail(out, p, "Effective URL", target.EffectiveURL)
	}
	status := fmt.Sprintf("%d", target.StatusCode)
	if text := http.StatusText(target.StatusCode); text != "" {
		status += " " + text
	}
	writeDetail(out, p, "Status", status)
	writeDetail(out, p, "Size", formatBytes(target.SnapshotSize))
	writeDetail(out, p, "SHA-256", target.SnapshotHash)
	if target.ETag != "" {
		writeDetail(out, p, "ETag", target.ETag)
	}
	if target.LastModified != "" {
		writeDetail(out, p, "Last modified", target.LastModified)
	}
	writeDetail(out, p, "Created", formatTime(target.CreatedAt))
	writeDetail(out, p, "Last check", formatTime(target.LastCheckedAt))
	writeDetail(out, p, "Last change", formatTime(target.LastChangedAt))
	writeDetail(out, p, "Next check", formatTime(target.NextCheckAt))
	if target.LastError != "" {
		writeDetail(out, p, "Last error", target.LastError)
	}
}

func writeDetail(out io.Writer, p palette, label, value string) {
	lines := strings.Split(value, "\n")
	fmt.Fprintf(out, "%s  %s\n", p.paint(ansiBoldCyan, padRight(label+":", 14)), lines[0])
	for _, line := range lines[1:] {
		fmt.Fprintf(out, "%16s%s\n", "", line)
	}
}

func healthColor(target model.Target) string {
	if target.ConsecutiveFailures > 0 {
		return ansiRed
	}
	return ansiGreen
}

func tableHealth(target model.Target) string {
	if target.ConsecutiveFailures > 0 {
		return fmt.Sprintf("● Failing (%d)", target.ConsecutiveFailures)
	}
	return "● Healthy"
}

func detailHealth(target model.Target) string {
	if target.ConsecutiveFailures > 0 {
		return fmt.Sprintf("● Failing (%d consecutive)", target.ConsecutiveFailures)
	}
	return "● Healthy"
}

func shortResourceType(resourceType string) string {
	switch resourceType {
	case model.ResourceJavaScript:
		return "JS"
	case model.ResourceHTML:
		return "HTML"
	default:
		return resourceType
	}
}

func compactDuration(value time.Duration) string {
	const day = 24 * time.Hour
	const week = 7 * day
	if value > day {
		remaining := value
		var result strings.Builder
		if weeks := remaining / week; weeks > 0 {
			fmt.Fprintf(&result, "%dw", weeks)
			remaining %= week
		}
		if days := remaining / day; days > 0 {
			fmt.Fprintf(&result, "%dd", days)
			remaining %= day
		}
		if remaining > 0 {
			result.WriteString(compactSubday(remaining))
		}
		return result.String()
	}
	if value > 0 && value%time.Hour == 0 {
		return fmt.Sprintf("%dh", int64(value/time.Hour))
	}
	if value > 0 && value%time.Minute == 0 {
		return fmt.Sprintf("%dm", int64(value/time.Minute))
	}
	return value.String()
}

func compactSubday(value time.Duration) string {
	if value >= time.Hour {
		hours := value / time.Hour
		remaining := value % time.Hour
		if remaining == 0 {
			return fmt.Sprintf("%dh", hours)
		}
		return fmt.Sprintf("%dh%s", hours, compactSubday(remaining))
	}
	if value > 0 && value%time.Minute == 0 {
		return fmt.Sprintf("%dm", value/time.Minute)
	}
	return value.String()
}

func compactSource(rawURL string) compactURL {
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return compactURL{host: rawURL}
	}
	host := strings.TrimPrefix(parsed.Hostname(), "www.")
	if domain, domainErr := publicsuffix.EffectiveTLDPlusOne(host); domainErr == nil {
		host = domain
	}
	if port := parsed.Port(); port != "" {
		host += ":" + port
	}
	filename := path.Base(parsed.Path)
	if filename == "." || filename == "/" || filename == "" {
		return compactURL{host: host}
	}
	return compactURL{host: host, file: filename}
}

func (source compactURL) String() string {
	if source.file == "" {
		return source.host
	}
	return source.host + sourceMarker + source.file
}

// fit shortens a source without cutting through the host/file marker. The
// file name is shown only when a readable part of it fits, and the host is
// shortened for it only while the host stays recognizable; otherwise the
// source becomes "host/…".
func (source compactURL) fit(maximum int) string {
	full := source.String()
	if source.file == "" || runeWidth(full) <= maximum || maximum <= runeWidth(sourcePathElided) {
		return truncateMiddle(full, maximum)
	}
	fileWidth := min(runeWidth(source.file), minSourceFileWidth)
	if room := maximum - runeWidth(source.host) - runeWidth(sourceMarker); room >= fileWidth {
		return source.host + sourceMarker + truncateMiddle(source.file, room)
	}
	if hostWidth := maximum - runeWidth(sourceMarker) - fileWidth; hostWidth >= minShortHostWidth {
		return truncateMiddle(source.host, hostWidth) + sourceMarker + truncateMiddle(source.file, fileWidth)
	}
	return truncateMiddle(source.host, maximum-runeWidth(sourcePathElided)) + sourcePathElided
}

func truncateMiddle(value string, maximum int) string {
	runes := []rune(value)
	if len(runes) <= maximum {
		return value
	}
	if maximum <= 1 {
		return "…"
	}
	left := (maximum - 1) / 2
	right := maximum - 1 - left
	return string(runes[:left]) + "…" + string(runes[len(runes)-right:])
}

func padRight(value string, width int) string {
	return value + strings.Repeat(" ", width-runeWidth(value))
}

func runeWidth(value string) int {
	return len([]rune(value))
}
