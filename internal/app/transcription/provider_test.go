package transcription

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap/zaptest"

	"telesrv/internal/domain"
)

// openAIRecorder serves an OpenAI compatible /audio/transcriptions endpoint and
// records how each request reached it.
type openAIRecorder struct {
	hits   atomic.Int32
	mu     sync.Mutex
	path   string
	auth   string
	model  string
	format string
	files  int
}

func (o *openAIRecorder) snapshot() (path, auth, model, format string, files int, hits int32) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.path, o.auth, o.model, o.format, o.files, o.hits.Load()
}

func (o *openAIRecorder) server(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.hits.Add(1)
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, "bad multipart", http.StatusBadRequest)
			return
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "missing file", http.StatusBadRequest)
			return
		}
		defer file.Close()
		o.mu.Lock()
		o.path = r.URL.Path
		o.auth = r.Header.Get("Authorization")
		o.model = r.FormValue("model")
		o.format = r.FormValue("response_format")
		o.files++
		o.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"text":"  hello from groq  "}`)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestTranscribeDocumentOpenAIBackend(t *testing.T) {
	recorder := &openAIRecorder{}
	server := recorder.server(t)
	svc := NewBackendService(
		newFakeTranscriptionStore(),
		&fakeFileSource{data: []byte("ogg"), total: 3},
		Backend{
			BaseURL: server.URL + "/v1/",
			APIKey:  "test-key",
			Model:   "whisper-large-v3-turbo",
		},
		time.Second,
		zaptest.NewLogger(t),
	)

	text, err := svc.transcribeDocument(context.Background(), 42)
	if err != nil {
		t.Fatalf("transcribeDocument: %v", err)
	}
	if text != "hello from groq" {
		t.Fatalf("text = %q, want trimmed remote answer", text)
	}
	path, auth, model, format, files, hits := recorder.snapshot()
	if path != "/v1/audio/transcriptions" {
		t.Fatalf("path = %q, want the OpenAI audio endpoint (trailing slash trimmed)", path)
	}
	if auth != "Bearer test-key" {
		t.Fatalf("Authorization = %q, want bearer key", auth)
	}
	if model != "whisper-large-v3-turbo" {
		t.Fatalf("model field = %q", model)
	}
	if format != "json" || files != 1 || hits != 1 {
		t.Fatalf("response_format = %q files = %d hits = %d", format, files, hits)
	}
}

// The rpc facing behavior must not change when the remote backend answers: the
// stored row and the pushed update still carry the plain text.
func TestTranscribeFileWithOpenAIBackendPushesText(t *testing.T) {
	recorder := &openAIRecorder{}
	server := recorder.server(t)
	store := newFakeTranscriptionStore()
	svc := NewBackendService(
		store,
		&fakeFileSource{data: []byte("ogg"), total: 3},
		Backend{Kind: KindOpenAI, BaseURL: server.URL + "/v1", APIKey: "test-key", Model: "whisper-large-v3-turbo"},
		time.Second,
		zaptest.NewLogger(t),
	)
	var pushed struct {
		mu   sync.Mutex
		user int64
		text string
		id   int64
	}
	svc.SetFileCompletionHandler(func(_ context.Context, userID int64, transcriptionID int64, text string) {
		pushed.mu.Lock()
		defer pushed.mu.Unlock()
		pushed.user, pushed.id, pushed.text = userID, transcriptionID, text
	})

	first, err := svc.TranscribeFile(context.Background(), 1001, domain.Document{ID: 909})
	if err != nil {
		t.Fatalf("TranscribeFile: %v", err)
	}
	if !first.Pending || first.TranscriptionID == 0 {
		t.Fatalf("first = %+v, want pending with id", first)
	}
	row := waitForDone(t, store, 909)
	if row.Text != "hello from groq" {
		t.Fatalf("stored text = %q", row.Text)
	}
	pushed.mu.Lock()
	user, id, text := pushed.user, pushed.id, pushed.text
	pushed.mu.Unlock()
	if user != 1001 || id != first.TranscriptionID || text != "hello from groq" {
		t.Fatalf("push = user %d id %d text %q", user, id, text)
	}
	if hits := recorder.hits.Load(); hits != 1 {
		t.Fatalf("remote hits = %d, want 1", hits)
	}
}

func TestBackendKindResolution(t *testing.T) {
	for _, tc := range []struct {
		name    string
		backend Backend
		want    string
	}{
		{name: "nothing configured", backend: Backend{}, want: ""},
		{name: "local url", backend: Backend{URL: "http://127.0.0.1:9000"}, want: KindLocal},
		{name: "openai base url", backend: Backend{BaseURL: "https://api.groq.com/openai/v1"}, want: KindOpenAI},
		{name: "api key only", backend: Backend{APIKey: "gsk"}, want: KindOpenAI},
		{name: "base url wins over url", backend: Backend{URL: "http://asr:9000", BaseURL: "https://api.groq.com/openai/v1"}, want: KindOpenAI},
		{name: "auto keyword and url", backend: Backend{Kind: "auto", URL: "http://asr:9000"}, want: KindLocal},
		{name: "explicit whisper alias", backend: Backend{Kind: "Whisper-Server", URL: "http://asr:9000"}, want: KindLocal},
		{name: "explicit groq alias", backend: Backend{Kind: "groq", BaseURL: "https://api.groq.com/openai/v1"}, want: KindOpenAI},
		{name: "unknown kind is kept", backend: Backend{Kind: "banana", URL: "http://asr:9000"}, want: "banana"},
	} {
		if got := normalizeBackendKind(tc.backend); got != tc.want {
			t.Errorf("%s: normalizeBackendKind() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestIncompleteOrUnknownBackendIsUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name    string
		backend Backend
	}{
		{name: "empty backend", backend: Backend{}},
		{name: "openai kind without base url", backend: Backend{Kind: KindOpenAI, Model: "m"}},
		{name: "local kind without url", backend: Backend{Kind: KindLocal}},
		{name: "unknown kind with url", backend: Backend{Kind: "banana", URL: "http://asr.invalid"}},
	} {
		svc := NewBackendService(newFakeTranscriptionStore(), &fakeFileSource{}, tc.backend, time.Second, zaptest.NewLogger(t))
		if svc.endpoint() != "" {
			t.Errorf("%s: endpoint() = %q, want empty", tc.name, svc.endpoint())
		}
		if _, err := svc.Transcribe(context.Background(), 1001, domain.Peer{Type: domain.PeerTypeUser, ID: 1002}, 7, domain.Document{ID: 1}); err != ErrUnavailable {
			t.Errorf("%s: err = %v, want ErrUnavailable", tc.name, err)
		}
	}
}

func TestEndpointPerKind(t *testing.T) {
	local := NewBackendService(newFakeTranscriptionStore(), &fakeFileSource{}, Backend{Kind: KindLocal, URL: "http://asr:9000/"}, time.Second, zaptest.NewLogger(t))
	if got := local.endpoint(); got != "http://asr:9000/inference" {
		t.Fatalf("local endpoint = %q", got)
	}
	remote := NewBackendService(newFakeTranscriptionStore(), &fakeFileSource{}, Backend{Kind: KindOpenAI, BaseURL: "https://api.groq.com/openai/v1/"}, time.Second, zaptest.NewLogger(t))
	if got := remote.endpoint(); got != "https://api.groq.com/openai/v1/audio/transcriptions" {
		t.Fatalf("openai endpoint = %q", got)
	}
}
