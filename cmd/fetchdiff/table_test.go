package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/BehiSecc/fetchdiff/internal/model"
)

func TestRenderTargetTableIsCompactAndAligned(t *testing.T) {
	targets := []model.Target{
		{
			Name: "SoundOn-ClientHomeBundle", ResourceType: model.ResourceJavaScript, Every: 24 * time.Hour,
			URL: "https://sf-soundon-fe.soundoncdn-us.com/obj/soundon-fe-tx/soundon/client-home/static/js/main.2a7cc22d.js",
		},
		{
			Name: "failing-target", ResourceType: model.ResourceHTML, Every: 30 * time.Minute,
			URL: "https://example.com/pages/index.html", ConsecutiveFailures: 2,
		},
	}
	var output bytes.Buffer
	renderTargetTable(&output, targets, false, 0)
	text := output.String()
	for _, expected := range []string{"┌", "NAME", "SoundOn-ClientHomeBundle", "JS", "24h", "● Healthy", "● Failing (2)", "main.2a7cc22d.js"} {
		if !strings.Contains(text, expected) {
			t.Fatalf("table is missing %q:\n%s", expected, text)
		}
	}
	if strings.Contains(text, targets[0].URL) || strings.Contains(text, "24h0m0s") || strings.Contains(text, "\x1b[") {
		t.Fatalf("table is not compact or color-free:\n%s", text)
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	wantWidth := runeWidth(lines[0])
	for _, line := range lines[1:] {
		if got := runeWidth(line); got != wantWidth {
			t.Fatalf("line width = %d, want %d:\n%s", got, wantWidth, text)
		}
	}
}

func TestRenderTargetTableKeepsFullNames(t *testing.T) {
	name := "Google-Cloud-PartnerHub-phAccountSettingsBundle"
	var output bytes.Buffer
	renderTargetTable(&output, []model.Target{{Name: name, ResourceType: model.ResourceJavaScript, Every: time.Hour, URL: "https://www.gstatic.com/a/b/m=base"}}, false, 0)
	if !strings.Contains(output.String(), " "+name+" ") {
		t.Fatalf("table truncated target name %q:\n%s", name, output.String())
	}
}

func TestRenderTargetTableColorsWhenEnabled(t *testing.T) {
	var output bytes.Buffer
	renderTargetTable(&output, []model.Target{{Name: "app", ResourceType: model.ResourceJavaScript, Every: time.Hour, URL: "https://example.com/app.js"}}, true, 0)
	if !strings.Contains(output.String(), ansiBoldCyan) || !strings.Contains(output.String(), ansiGreen) || !strings.Contains(output.String(), ansiDim) {
		t.Fatalf("colored table:\n%q", output.String())
	}
	if colorEnabled(&output) {
		t.Fatal("non-terminal writer unexpectedly enabled colors")
	}
}

func TestRenderTargetDetailsIncludesFullMetadata(t *testing.T) {
	target := model.Target{
		Name: "production-js", URL: "https://cdn.example.com/assets/app.js", ResourceType: model.ResourceJavaScript,
		Note:  "Primary bundle\nReviewed by the web team",
		Every: 24 * time.Hour, StatusCode: 200, SnapshotSize: 188416,
		SnapshotHash: strings.Repeat("a", 64), CreatedAt: time.Date(2026, 8, 7, 10, 0, 0, 0, time.UTC),
		LastCheckedAt: time.Date(2026, 8, 7, 11, 0, 0, 0, time.UTC), NextCheckAt: time.Date(2026, 8, 8, 11, 0, 0, 0, time.UTC),
	}
	var output bytes.Buffer
	renderTargetDetails(&output, target, false)
	text := output.String()
	for _, expected := range []string{target.Name, target.URL, "● Healthy", "JavaScript", "24h", "200 OK", "184.0 KB", target.SnapshotHash, "2026-08-08 11:00 UTC", "Note:           Primary bundle\n                Reviewed by the web team"} {
		if !strings.Contains(text, expected) {
			t.Fatalf("details are missing %q:\n%s", expected, text)
		}
	}
}

func TestCompactSourceAndTruncation(t *testing.T) {
	if got := compactSource("https://www.example.com/a/very/long/path/app.123.js?x=1").String(); got != "example.com/…/app.123.js" {
		t.Fatalf("source = %q", got)
	}
	if got := truncateMiddle("abcdefghijklmnopqrstuvwxyz", 9); runeWidth(got) != 9 || !strings.Contains(got, "…") {
		t.Fatalf("truncated = %q", got)
	}
}

func wideTargets() []model.Target {
	return []model.Target{
		{Name: "Antigravity-Remote-Control-Transport-proxyCommand-client", ResourceType: model.ResourceJavaScript, Every: 24 * time.Hour, URL: "https://www.gstatic.com/_/mss/boq-one-google/_/js/k=boq.x/m=PGmR6b"},
		{Name: "GVRP-Cloud", ResourceType: "Text", Every: 48 * time.Hour, URL: "https://raw.githubusercontent.com/google/bughunters/refs/heads/main/cloud_tiers/cloud-tiers.asciipb"},
		{Name: "Shopify-Store-Unauth-XSS-theme-predictive-search", ResourceType: model.ResourceJavaScript, Every: 24 * time.Hour, URL: "https://haboo-vehvkbld.myshopify.com/cdn/shop/t/3/assets/predictive-search.js", ConsecutiveFailures: 7},
		{Name: "Looker-XSS-Unauth-looker-embed-messages", ResourceType: model.ResourceJavaScript, Every: 24 * time.Hour, URL: "https://static-b.lookercdn.com/26.22.2/webpack/en/src_legacy_embed_embed_messages_ts-22240f-216083c3ad79e14f0849.chunk.js"},
	}
}

func tableCells(line string) []string {
	cells := strings.Split(line, "│")
	for index := range cells {
		cells[index] = strings.TrimSpace(cells[index])
	}
	return cells
}

func TestRenderTargetTableFitsTerminalWidth(t *testing.T) {
	targets := wideTargets()
	for _, maxWidth := range []int{116, 80} {
		var output bytes.Buffer
		renderTargetTable(&output, targets, false, maxWidth)
		text := output.String()
		lines := strings.Split(strings.TrimSpace(text), "\n")
		wantWidth := runeWidth(lines[0])
		if wantWidth > maxWidth {
			t.Fatalf("table width = %d, want at most %d:\n%s", wantWidth, maxWidth, text)
		}
		for _, line := range lines[1:] {
			if got := runeWidth(line); got != wantWidth {
				t.Fatalf("line width = %d, want %d:\n%s", got, wantWidth, text)
			}
		}
		for _, line := range lines[3 : len(lines)-1] {
			if source := tableCells(line)[5]; !wellFormedSource(source) {
				t.Fatalf("source %q lost its host/file marker at width %d:\n%s", source, maxWidth, text)
			}
		}
		if !strings.Contains(text, "● Failing (7)") {
			t.Fatalf("health column missing at width %d:\n%s", maxWidth, text)
		}
	}
}

func TestRenderTargetTablePrefersFullNamesOverSource(t *testing.T) {
	targets := wideTargets()
	var output bytes.Buffer
	renderTargetTable(&output, targets, false, 116)
	for _, target := range targets {
		if !strings.Contains(output.String(), " "+target.Name+" ") {
			t.Fatalf("name %q truncated although the source column could shrink:\n%s", target.Name, output.String())
		}
	}
	output.Reset()
	renderTargetTable(&output, targets, false, 80)
	if got := tableCells(strings.Split(output.String(), "\n")[3])[1]; !strings.HasPrefix(got, "Antigravity-") || !strings.HasSuffix(got, "-client") || !strings.Contains(got, "…") {
		t.Fatalf("narrow name = %q, want start and end kept around an ellipsis", got)
	}
}

// wellFormedSource reports whether a shortened source still shows where its
// host ends: either "host/…/file" or "host/…", never an ellipsis cut into
// the marker.
func wellFormedSource(source string) bool {
	return strings.Count(source, sourceMarker) <= 1 && strings.Contains(source, sourcePathElided) &&
		!strings.Contains(source, "……") && !strings.Contains(source, "…"+sourcePathElided)
}

func TestCompactSourceFitKeepsHostAndFileApart(t *testing.T) {
	tests := []struct {
		url   string
		width int
		want  string
	}{
		{"https://raw.githubusercontent.com/google/bughunters/refs/heads/main/cloud_tiers/cloud-tiers.asciipb", 44, "raw.githubusercontent.com/…/cloud-t….asciipb"},
		{"https://raw.githubusercontent.com/google/bughunters/refs/heads/main/cloud_tiers/cloud-tiers.asciipb", 22, "raw.githu…ontent.com/…"},
		{"https://haboo-vehvkbld.myshopify.com/cdn/shop/t/3/assets/predictive-search.js", 44, "haboo-vehvkbld.myshopify.com/…/predic…rch.js"},
		{"https://lf16-tiktok-common.ttwstatic.com/obj/ttfe-malisg/artist/static/js/page.84d5a12f.js", 22, "ttwstatic.com/…"},
		{"https://antigravity.static.usercontent.goog/web/2.33.0/main.js", 44, "antigravity.stat….usercontent.goog/…/main.js"},
		{"https://antigravity.static.usercontent.goog/web/2.33.0/main.js", 22, "antigravi…ntent.goog/…"},
		{"https://www.google.com/a/b/1960231951-studio_compiled.js", 22, "google.com/…/1960…d.js"},
		{"https://www.gstatic.com/_/js/k=boq.x/m=dAGfGb", 22, "gstatic.com/…/m=dAGfGb"},
		{"https://example.com/", 16, "example.com"},
	}
	for _, test := range tests {
		if got := compactSource(test.url).fit(test.width); got != test.want {
			t.Fatalf("fit(%q, %d) = %q, want %q", test.url, test.width, got, test.want)
		}
	}
	for width := minSourceWidth; width <= maxSourceWidth; width++ {
		got := compactSource("https://static-b.lookercdn.com/26.22.2/webpack/en/src_legacy_embed_messages-216083c3ad79e14f0849.chunk.js").fit(width)
		if runeWidth(got) > width || !wellFormedSource(got) {
			t.Fatalf("fit at width %d = %q", width, got)
		}
	}
}
