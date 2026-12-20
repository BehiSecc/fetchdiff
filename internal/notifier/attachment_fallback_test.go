package notifier

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BehiSecc/fetchdiff/internal/model"
	"github.com/projectdiscovery/notify/pkg/providers/custom"
	"github.com/projectdiscovery/notify/pkg/providers/discord"
	"github.com/projectdiscovery/notify/pkg/providers/slack"
	providersmtp "github.com/projectdiscovery/notify/pkg/providers/smtp"
	"github.com/projectdiscovery/notify/pkg/providers/telegram"
)

func largeHTMLReport() []byte {
	var b bytes.Buffer
	b.WriteString("<!doctype html><html><head><title>FetchDiff · Huge</title></head><body>")
	for i := 0; i < 400; i++ {
		b.WriteString(`<div class="diff-row addition"><span class="line-no">1</span><span class="line-no">2</span><span class="sign">+</span><code>const value = "repeated line for compression test";</code></div>`)
	}
	b.WriteString("</body></html>")
	return b.Bytes()
}

func extractCompactedHTML(t *testing.T, compact []byte) string {
	t.Helper()
	text := string(compact)
	startTag := `<script type="application/gzip+base64" id="fetchdiff-gz">`
	start := strings.Index(text, startTag)
	if start < 0 {
		t.Fatalf("missing embedded gzip payload in compact HTML")
	}
	rest := text[start+len(startTag):]
	end := strings.Index(rest, `</script>`)
	if end < 0 {
		t.Fatalf("unterminated embedded gzip payload")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rest[:end]))
	if err != nil {
		t.Fatalf("decode base64: %v", err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer reader.Close()
	decoded, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	return string(decoded)
}

func TestDiscordAttachmentCompactsOn413(t *testing.T) {
	original := largeHTMLReport()
	var attempts atomic.Int32
	var receivedFilename string
	var receivedBody []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		attempt := attempts.Add(1)
		reader, err := request.MultipartReader()
		if err != nil {
			t.Errorf("attempt %d: expected multipart upload: %v", attempt, err)
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		var fileBytes []byte
		var fileName string
		for {
			part, err := reader.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("part: %v", err)
				return
			}
			content, _ := io.ReadAll(part)
			if part.FormName() == "files[0]" {
				fileName = part.FileName()
				fileBytes = content
			}
		}
		if len(fileBytes) > 8*1024 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = w.Write([]byte(`{"message": "Request entity too large", "code": 40005}`))
			return
		}
		receivedFilename = fileName
		receivedBody = fileBytes
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	client, err := New(Config{Discord: []*discord.Options{{ID: "alerts", DiscordWebHookURL: server.URL, DiscordWebHookUsername: "FetchDiff"}}})
	if err != nil {
		t.Fatal(err)
	}
	state := dispatcherStore(t)
	now := time.Now().UTC()
	target := model.Target{ID: "target-1", Revision: 1, Name: "Huge-App", URL: "https://example.com/huge.js"}
	if err := state.CreateTarget(target, model.HistoryEntry{TargetID: target.ID, CheckedAt: now, Outcome: model.OutcomeBaseline}); err != nil {
		t.Fatal(err)
	}
	target.Revision++
	event := model.Notification{
		ID: "event-1", Kind: model.OutcomeChanged, TargetID: target.ID, TargetName: target.Name, CreatedAt: now,
		Text:       "🔄 JavaScript changed · Huge-App\nReport: fetchdiff-Huge-App.html\n",
		Attachment: &model.Attachment{Name: "fetchdiff-Huge-App.html", ContentType: "text/html; charset=utf-8", Data: original},
		Deliveries: map[string]model.DeliveryState{"discord:alerts": {}},
	}
	if err := state.CommitTarget(target, 1, nil, []model.Notification{event}); err != nil {
		t.Fatal(err)
	}

	dispatcher := NewDispatcher(client, state)
	dispatcher.now = func() time.Time { return now }
	report := dispatcher.Drain(context.Background())
	if report.Err() != nil || report.Delivered != 1 || report.Pending != 0 {
		t.Fatalf("report = %#v", report)
	}
	if attempts.Load() != 2 {
		t.Fatalf("attempts = %d, want 2 (raw 413 then compact 200)", attempts.Load())
	}
	if receivedFilename != "fetchdiff-Huge-App.html" {
		t.Fatalf("filename = %q", receivedFilename)
	}
	if len(receivedBody) >= len(original) {
		t.Fatalf("compact size %d was not smaller than original %d", len(receivedBody), len(original))
	}
	if got := extractCompactedHTML(t, receivedBody); got != string(original) {
		t.Fatalf("decompressed HTML does not match original")
	}
}

func TestDiscordFallsBackToTextOnlyWhenCompactedStill413(t *testing.T) {
	var multipartAttempts atomic.Int32
	var textPayload map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if strings.HasPrefix(request.Header.Get("Content-Type"), "multipart/") {
			multipartAttempts.Add(1)
			_, _ = io.Copy(io.Discard, request.Body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			_, _ = w.Write([]byte(`{"message": "Request entity too large", "code": 40005}`))
			return
		}
		if err := json.NewDecoder(request.Body).Decode(&textPayload); err != nil {
			t.Errorf("decode text payload: %v", err)
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer server.Close()

	client, err := New(Config{Discord: []*discord.Options{{ID: "alerts", DiscordWebHookURL: server.URL, DiscordWebHookUsername: "FetchDiff"}}})
	if err != nil {
		t.Fatal(err)
	}
	state := dispatcherStore(t)
	now := time.Now().UTC()
	target := model.Target{ID: "target-1", Revision: 1, Name: "Huge-App", URL: "https://example.com/huge.js"}
	if err := state.CreateTarget(target, model.HistoryEntry{TargetID: target.ID, CheckedAt: now, Outcome: model.OutcomeBaseline}); err != nil {
		t.Fatal(err)
	}
	target.Revision++
	event := model.Notification{
		ID: "event-1", Kind: model.OutcomeChanged, TargetID: target.ID, TargetName: target.Name, CreatedAt: now,
		Text:       "🔄 JavaScript changed · Huge-App\nSize: 4.3 MB → 4.3 MB\n",
		Attachment: &model.Attachment{Name: "fetchdiff-Huge-App.html", ContentType: "text/html; charset=utf-8", Data: largeHTMLReport()},
		Deliveries: map[string]model.DeliveryState{"discord:alerts": {}},
	}
	if err := state.CommitTarget(target, 1, nil, []model.Notification{event}); err != nil {
		t.Fatal(err)
	}

	dispatcher := NewDispatcher(client, state)
	dispatcher.now = func() time.Time { return now }
	report := dispatcher.Drain(context.Background())
	if report.Err() != nil || report.Delivered != 1 || report.Pending != 0 {
		t.Fatalf("report = %#v", report)
	}
	if multipartAttempts.Load() != 2 {
		t.Fatalf("multipart attempts = %d, want 2 (raw + compacted)", multipartAttempts.Load())
	}
	content, _ := textPayload["content"].(string)
	if !strings.Contains(content, "Huge-App") || !strings.Contains(content, "Attachment omitted:") || !strings.Contains(content, "fetchdiff diff Huge-App") {
		t.Fatalf("unexpected fallback content:\n%s", content)
	}
	if textPayload["username"] != "FetchDiff" {
		t.Fatalf("username = %#v", textPayload["username"])
	}
}

func TestDispatcherPersistsTextOnlyFallbackAcrossChunkRetry(t *testing.T) {
	var multipartAttempts atomic.Int32
	var textAttempts atomic.Int32
	var delivered []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if strings.HasPrefix(request.Header.Get("Content-Type"), "multipart/") {
			multipartAttempts.Add(1)
			_, _ = io.Copy(io.Discard, request.Body)
			http.Error(w, "too large", http.StatusRequestEntityTooLarge)
			return
		}
		call := textAttempts.Add(1)
		body, _ := io.ReadAll(request.Body)
		if call == 2 {
			http.Error(w, "try later", http.StatusServiceUnavailable)
			return
		}
		delivered = append(delivered, string(body))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	client, err := New(Config{Custom: []*CustomOptions{{
		Options:         custom.Options{ID: "upload", CustomWebhookURL: server.URL, CustomMethod: http.MethodPost, CustomFormat: "{{data}}"},
		CustomMultipart: true,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	state := dispatcherStore(t)
	now := time.Now().UTC()
	target := model.Target{ID: "target-1", Revision: 1, Name: "app", URL: "https://example.com/app.js"}
	if err := state.CreateTarget(target, model.HistoryEntry{TargetID: target.ID, CheckedAt: now, Outcome: model.OutcomeBaseline}); err != nil {
		t.Fatal(err)
	}
	target.Revision++
	event := model.Notification{
		ID: "event-1", Kind: model.OutcomeChanged, TargetID: target.ID, TargetName: target.Name, CreatedAt: now,
		Text:       strings.Repeat("line-item ", 150),
		Attachment: &model.Attachment{Name: "data.bin", ContentType: "application/octet-stream", Data: []byte("binary")},
		Deliveries: map[string]model.DeliveryState{"custom:upload": {}},
	}
	if err := state.CommitTarget(target, 1, nil, []model.Notification{event}); err != nil {
		t.Fatal(err)
	}

	dispatcher := NewDispatcher(client, state)
	dispatcher.now = func() time.Time { return now }
	first := dispatcher.Drain(context.Background())
	if first.Err() == nil || first.Pending != 1 {
		t.Fatalf("first report = %#v", first)
	}
	pending, err := state.Notifications()
	if err != nil {
		t.Fatal(err)
	}
	if !pending[0].Deliveries["custom:upload"].TextOnly || pending[0].Deliveries["custom:upload"].NextChunk != 1 {
		t.Fatalf("delivery state = %#v", pending[0].Deliveries["custom:upload"])
	}

	dispatcher.now = func() time.Time { return now.Add(31 * time.Second) }
	second := dispatcher.Drain(context.Background())
	if second.Err() != nil || second.Delivered != 1 || second.Pending != 0 {
		t.Fatalf("second report = %#v", second)
	}
	if multipartAttempts.Load() != 1 {
		t.Fatalf("multipart attempts = %d, want 1 (never retried after fallback)", multipartAttempts.Load())
	}
	if len(delivered) != 2 || !strings.Contains(strings.Join(delivered, "\n"), "Attachment omitted:") {
		t.Fatalf("delivered = %#v", delivered)
	}
}

func TestAttachmentTooLargeDetectionAcrossProviders(t *testing.T) {
	t.Run("telegram", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"ok":false,"description":"Bad Request: file is too big"}`)
		}))
		defer server.Close()
		sender := newTelegramAttachmentSender(&telegram.Options{TelegramAPIKey: "tok", TelegramChatID: "123", TelegramFormat: "{{data}}"})
		sender.baseURL = server.URL
		if err := sender.SendAttachment(context.Background(), "changed", testAttachment); !errors.Is(err, ErrAttachmentTooLarge) {
			t.Fatalf("err = %v, want ErrAttachmentTooLarge", err)
		}
	})

	t.Run("slack", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "file_too_large"})
		}))
		defer server.Close()
		sender := newSlackAttachmentSender(&slack.Options{SlackToken: "xoxb-test", SlackChannel: "C123", SlackFormat: "{{data}}"})
		sender.apiURL = server.URL
		if err := sender.SendAttachment(context.Background(), "changed", testAttachment); !errors.Is(err, ErrAttachmentTooLarge) {
			t.Fatalf("err = %v, want ErrAttachmentTooLarge", err)
		}
	})

	t.Run("smtp552", func(t *testing.T) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		go func() {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			r, w := bufio.NewReader(conn), bufio.NewWriter(conn)
			write := func(v string) { _, _ = w.WriteString(v); _ = w.Flush() }
			write("220 localhost ESMTP\r\n")
			for {
				line, err := r.ReadString('\n')
				if err != nil {
					return
				}
				cmd := strings.ToUpper(strings.TrimSpace(line))
				switch {
				case strings.HasPrefix(cmd, "EHLO"):
					write("250-localhost\r\n250 8BITMIME\r\n")
				case cmd == "DATA":
					write("354 Go\r\n")
					for {
						l, err := r.ReadString('\n')
						if err != nil || l == ".\r\n" {
							break
						}
					}
					write("552 5.3.4 Message size exceeds fixed maximum message size\r\n")
				case cmd == "QUIT":
					write("221 bye\r\n")
					return
				default:
					write("250 OK\r\n")
				}
			}
		}()
		sender := newSMTPAttachmentSender(&providersmtp.Options{Server: listener.Addr().String(), FromAddress: "from@example.com", SMTPCC: []string{"to@example.com"}, Subject: "test", DisableStartTLS: true})
		if err := sender.SendAttachment(context.Background(), "changed", testAttachment); !errors.Is(err, ErrAttachmentTooLarge) {
			t.Fatalf("err = %v, want ErrAttachmentTooLarge", err)
		}
	})

	t.Run("redactPreservesTooLarge", func(t *testing.T) {
		raw := wrapAttachmentTooLarge(errors.New("failed https://discord.com/api/webhooks/123456789012345678/super-secret-token"))
		redacted := redactError(raw, []string{"super-secret-token"})
		if !errors.Is(redacted, ErrAttachmentTooLarge) {
			t.Fatalf("ErrAttachmentTooLarge was lost during redaction")
		}
		if strings.Contains(redacted.Error(), "super-secret-token") {
			t.Fatalf("secret leaked: %s", redacted.Error())
		}
	})
}
