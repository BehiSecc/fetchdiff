package notifier

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/BehiSecc/fetchdiff/internal/model"
)

const compactHTMLMarker = "<!-- fetchdiff-compact-html-v1 -->"

// ErrAttachmentTooLarge reports that a notification provider rejected an
// attachment because the payload exceeded its upload size limit.
var ErrAttachmentTooLarge = errors.New("attachment exceeds provider size limit")

type attachmentTooLargeError struct {
	err error
}

func (e attachmentTooLargeError) Error() string { return e.err.Error() }

func (e attachmentTooLargeError) Unwrap() error { return e.err }

func (e attachmentTooLargeError) Is(target error) bool { return target == ErrAttachmentTooLarge }

func wrapAttachmentTooLarge(err error) error {
	if err == nil {
		return nil
	}
	return attachmentTooLargeError{err: err}
}

func isHTMLAttachment(attachment Attachment) bool {
	contentType := strings.ToLower(strings.TrimSpace(attachment.ContentType))
	if strings.HasPrefix(contentType, "text/html") {
		return true
	}
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(attachment.Name)))
	return ext == ".html" || ext == ".htm"
}

// compactHTMLAttachment packs a large HTML report into a self-contained offline
// HTML document whose payload is gzip-compressed and inflated in the browser.
func compactHTMLAttachment(attachment Attachment) (Attachment, bool) {
	if !isHTMLAttachment(attachment) || len(attachment.Data) == 0 {
		return Attachment{}, false
	}
	if bytes.Contains(attachment.Data, []byte(compactHTMLMarker)) {
		return Attachment{}, false
	}
	var compressed bytes.Buffer
	writer, err := gzip.NewWriterLevel(&compressed, gzip.BestCompression)
	if err != nil {
		return Attachment{}, false
	}
	if _, err := writer.Write(attachment.Data); err != nil {
		_ = writer.Close()
		return Attachment{}, false
	}
	if err := writer.Close(); err != nil {
		return Attachment{}, false
	}
	encoded := base64.StdEncoding.EncodeToString(compressed.Bytes())

	var output bytes.Buffer
	output.Grow(len(encoded) + 1400)
	output.WriteString(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>FetchDiff · Loading report…</title>
<style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:#f3f1ff;color:#191724;font:14px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif}.card{max-width:460px;margin:24px;padding:24px 28px;border:1px solid #ddd9ef;border-radius:20px;background:#fffefd;box-shadow:0 20px 60px rgba(49,37,109,.10)}h1{margin:0 0 8px;font-size:18px;color:#4033c7}p{margin:0;color:#6c687d}</style>
</head><body>` + compactHTMLMarker + `
<main class="card"><h1 id="t">Opening FetchDiff report…</h1><p id="m">Decompressing full offline diff locally in your browser.</p><noscript><p>JavaScript is required to unpack this compressed FetchDiff report.</p></noscript></main>
<script type="application/gzip+base64" id="fetchdiff-gz">`)
	output.WriteString(encoded)
	output.WriteString(`</script>
<script>(async()=>{const setErr=e=>{document.getElementById("t").textContent="Unable to open report";document.getElementById("m").textContent=e;};if(typeof DecompressionStream==="undefined"){setErr("This browser does not support DecompressionStream. Open in a modern browser or run fetchdiff diff locally.");return;}try{const b64=document.getElementById("fetchdiff-gz").textContent.trim();const bin=atob(b64);const bytes=new Uint8Array(bin.length);for(let i=0;i<bin.length;i++)bytes[i]=bin.charCodeAt(i);const stream=new Blob([bytes]).stream().pipeThrough(new DecompressionStream("gzip"));const html=await new Response(stream).text();document.open();document.write(html);document.close();}catch(e){setErr("Failed to decompress report: "+e);}})();</script>
</body></html>`)

	if output.Len() >= len(attachment.Data) {
		return Attachment{}, false
	}
	compacted := attachment
	compacted.Data = output.Bytes()
	return compacted, true
}

func attachmentOmittedText(event model.Notification) string {
	base := strings.TrimRight(event.Text, "\n")
	size := ""
	if event.Attachment != nil && len(event.Attachment.Data) > 0 {
		size = fmt.Sprintf(" (%s)", formatAttachmentSize(len(event.Attachment.Data)))
	}
	hint := "Run `fetchdiff diff` locally to inspect it."
	if name := strings.TrimSpace(event.TargetName); name != "" {
		hint = fmt.Sprintf("Run `fetchdiff diff %s` locally to inspect it.", name)
	}
	note := fmt.Sprintf("Attachment omitted: report%s exceeded provider size limit. %s", size, hint)
	if base == "" {
		return note
	}
	return base + "\n" + note
}

func formatAttachmentSize(size int) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	value := float64(size) / 1024
	if value >= 1024 {
		return fmt.Sprintf("%.1f MB", value/1024)
	}
	return fmt.Sprintf("%.1f KB", value)
}
