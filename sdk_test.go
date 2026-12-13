package lakeview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func answer(status int, header map[string]string, body string) *http.Response {
	h := http.Header{}
	for name, value := range header {
		h.Set(name, value)
	}
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
}

// testClient returns a client whose API and storage requests all go to
// handle, and which never really waits.
func testClient(handle roundTrip) *Client {
	client := New("secret-token", WithBaseURL("https://api.example.test/api/v1"),
		WithHTTPClient(&http.Client{Transport: handle}), WithStorageHTTPClient(&http.Client{Transport: handle}))
	client.sleep = func(context.Context, time.Duration) error { return nil }
	return client
}

const notFound = `{"errors":[{"status":"404","code":"resource_not_found","title":"Not found","meta":{"retryable":false,"remediation":"Check the id.","category":"invalid_request"}}]}`

var ulid = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

func TestTwoCallsNeverShareAnIdempotencyKey(t *testing.T) {
	var keys []string
	client := testClient(func(r *http.Request) (*http.Response, error) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		if len(keys) == 1 {
			return answer(503, nil, `{}`), nil
		}
		return answer(204, nil, ""), nil
	})
	for range 2 {
		if err := client.Videos.Delete(context.Background(), "vid-1"); err != nil {
			t.Fatal(err)
		}
	}
	if len(keys) != 3 || keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("the two tries of the first call must share one key, got %q", keys)
	}
	if keys[2] == "" || keys[2] == keys[0] {
		t.Errorf("the second call reused the first call's key %q", keys[2])
	}
}

func TestTraceIDIsFreshForEachCallAndSharedByItsTries(t *testing.T) {
	var sent []string
	client := testClient(func(r *http.Request) (*http.Response, error) {
		sent = append(sent, r.Header.Get(TraceIDHeader))
		if len(sent) == 1 {
			return nil, errors.New("connection refused")
		}
		return answer(204, nil, ""), nil
	})
	ctx := context.Background()
	_ = client.Videos.Delete(ctx, "vid-1")
	_ = client.Videos.Delete(WithTraceID(ctx, "  "), "vid-1")
	_ = client.Videos.Delete(WithTraceID(ctx, "01jq8z5k3v9x2m4n6p8r0t1w3y"), "vid-1")
	if len(sent) != 4 {
		t.Fatalf("sent %d requests, want 4", len(sent))
	}
	if !ulid.MatchString(sent[0]) || sent[0] != sent[1] {
		t.Errorf("both tries of a call must carry one fresh ULID, got %q and %q", sent[0], sent[1])
	}
	if !ulid.MatchString(sent[2]) || sent[2] == sent[0] {
		t.Errorf("a blank trace id must give a fresh ULID of its own, got %q after %q", sent[2], sent[0])
	}
	if sent[3] != "01jq8z5k3v9x2m4n6p8r0t1w3y" {
		t.Errorf("the caller's trace id was sent as %q", sent[3])
	}
}

func TestOneUploadSharesOneTraceIDAndStorageNeverSeesIt(t *testing.T) {
	var whole conformanceCase
	for _, c := range loadCases(t) {
		if c.ID == "uploads/whole-file" {
			whole = c
		}
	}
	script := &scriptedHTTP{exchanges: whole.Exchanges, keys: map[string]string{}}
	api := map[string]bool{}
	client := testClient(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.example.test":
			api[r.Header.Get(TraceIDHeader)] = true
		default:
			if _, carried := r.Header[TraceIDHeader]; carried || r.Header.Get("Authorization") != "" {
				t.Errorf("the storage request to %s carries the trace id or the token", r.URL.Path)
			}
		}
		return script.RoundTrip(r)
	})
	file := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(file, []byte(whole.Files["clip.mp4"]), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Uploads.Start(context.Background(), file, UploadOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(api) != 1 {
		t.Errorf("the API requests of one upload carried %d trace ids, want 1: %v", len(api), api)
	}
}

func TestAnAPIErrorCarriesTheTraceID(t *testing.T) {
	header := map[string]string{TraceIDHeader: "from-the-server"}
	client := testClient(func(r *http.Request) (*http.Response, error) { return answer(404, header, notFound), nil })
	ctx := WithTraceID(context.Background(), "01JQ8Z5K3V9X2M4N6P8R0T1W3Y")

	_, err := client.Videos.Get(ctx, "vid-1", VideosGetParams{})
	var apiError *APIError
	if !errors.As(err, &apiError) || apiError.TraceID != "from-the-server" || !strings.Contains(err.Error(), "from-the-server") {
		t.Errorf("want the server's trace id on the error and in its message, got %v", err)
	}

	delete(header, TraceIDHeader)
	_, err = client.Videos.Get(ctx, "vid-1", VideosGetParams{})
	if !errors.As(err, &apiError) || apiError.TraceID != "01JQ8Z5K3V9X2M4N6P8R0T1W3Y" {
		t.Errorf("without the header the error must carry the id that was sent, got %v", err)
	}

	client = testClient(func(r *http.Request) (*http.Response, error) { return nil, errors.New("connection refused") })
	_, err = client.Videos.Get(ctx, "vid-1", VideosGetParams{})
	var transport *TransportError
	if !errors.As(err, &transport) || transport.TraceID != "01JQ8Z5K3V9X2M4N6P8R0T1W3Y" || !strings.Contains(err.Error(), "01JQ8Z5K3V9X2M4N6P8R0T1W3Y") {
		t.Errorf("an error without an answer must carry the id that was sent, got %v", err)
	}
}

func TestULIDsSortByTime(t *testing.T) {
	early, late := newULID(time.UnixMilli(1_700_000_000_000)), newULID(time.UnixMilli(1_700_000_000_001))
	if !ulid.MatchString(early) || early[:10] != "01HF7YAT00" || late[:10] <= early[:10] {
		t.Errorf("ULIDs %s and %s do not hold their times", early, late)
	}
	if first, second := newULID(time.Now()), newULID(time.Now()); first == second {
		t.Error("two ULIDs are equal")
	}
}

func TestTheTokenAndSignaturesStayOutOfOutput(t *testing.T) {
	const signature = "X-Amz-Signature=very-secret"
	manifest := `{"export":{"scope":"video","tiers":[],"expires_in_seconds":60},"counts":{"videos":1,"objects":1},"videos":[],
		"objects":[{"video_id":"v","kind":"source","type":null,"language":null,"key":"a.mp4","url":"https://storage.example.test/a.mp4?` + signature + `"}]}`
	fail := false
	client := testClient(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "storage.example.test" && fail:
			return nil, fmt.Errorf("Get %q: connection refused", r.URL.String())
		case r.URL.Host == "storage.example.test":
			return answer(404, nil, ""), nil
		case strings.HasSuffix(r.URL.Path, "/export"):
			return answer(200, nil, manifest), nil
		case strings.HasSuffix(r.URL.Path, "/gone"):
			return answer(404, nil, notFound), nil
		}
		return nil, errors.New("connection refused")
	})
	ctx := context.Background()
	var log bytes.Buffer
	slog.New(slog.NewTextHandler(&log, nil)).Info("client", "client", client)
	slog.New(slog.NewTextHandler(&log, nil)).Info("client", "client", *client)
	outputs := []string{fmt.Sprintf("%v %+v %#v %s", client, client, client, client), fmt.Sprintf("%v %+v %#v", *client, *client, *client), log.String()}

	_, err := client.Videos.Get(ctx, "gone", VideosGetParams{})
	outputs = append(outputs, err.Error(), fmt.Sprintf("%+v %#v", err, err))
	_, err = client.Videos.Get(ctx, "unreachable", VideosGetParams{})
	outputs = append(outputs, err.Error())
	for _, noAnswer := range []bool{false, true} {
		fail = noAnswer
		_, err = client.Exports.Video(ctx, "vid-1", t.TempDir(), ExportOptions{})
		if !errors.Is(err, ErrStorage) {
			t.Fatalf("want a storage error, got %v", err)
		}
		outputs = append(outputs, err.Error(), fmt.Sprintf("%+v %#v", err, err))
	}
	for _, output := range outputs {
		if strings.Contains(output, "secret-token") || strings.Contains(output, "very-secret") {
			t.Errorf("a secret is in the output: %s", output)
		}
	}
}

func TestStorageRequestsNeverFollowARedirect(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the redirect was followed")
	}))
	defer elsewhere.Close()
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
	}))
	defer storage.Close()

	// A caller's own storage client must not bring redirects back either.
	for _, client := range []*Client{New("secret-token"), New("secret-token", WithStorageHTTPClient(&http.Client{}))} {
		_, err := client.download(context.Background(), storage.URL+"/object", filepath.Join(t.TempDir(), "object"))
		var failure *StorageError
		if !errors.As(err, &failure) || failure.Status != http.StatusTemporaryRedirect {
			t.Errorf("want a storage error with status 307, got %v", err)
		}
	}
}

func TestAShortDownloadIsTriedAgainAndLeavesNoPartialFile(t *testing.T) {
	tries := 0
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tries++
		w.Header().Set("Content-Length", "10")
		if tries == 1 || r.URL.Path == "/always-short" {
			// Fewer bytes than promised: the server cuts the connection.
			_, _ = w.Write([]byte("0123"))
			return
		}
		_, _ = w.Write([]byte("0123456789"))
	}))
	defer storage.Close()
	client := New("secret-token")
	client.sleep = func(context.Context, time.Duration) error { return nil }
	dir := t.TempDir()

	download := func(path string) error {
		return client.retryingStorage(context.Background(), func() error {
			_, err := client.download(context.Background(), storage.URL+path, filepath.Join(dir, "object"))
			return err
		})
	}
	if err := download("/always-short"); !errors.Is(err, ErrStorage) || tries != 3 {
		t.Fatalf("want a storage error after 3 tries, got %v after %d", err, tries)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("a failed download left %d files behind", len(entries))
	}
	tries = 0
	if err := download("/object"); err != nil || tries != 2 {
		t.Fatalf("want success on the second try, got %v after %d", err, tries)
	}
	if content, _ := os.ReadFile(filepath.Join(dir, "object")); string(content) != "0123456789" {
		t.Errorf("the file holds %q", content)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("the folder holds %d files, want only the download", len(entries))
	}
}

// manualTimer stands in for the silence timer: the test fires it by hand, so
// no test waits 60 seconds.
type manualTimer struct {
	started time.Duration
	fire    func()
	resets  atomic.Int32
}

func (m *manualTimer) Reset(time.Duration) bool { m.resets.Add(1); return true }
func (m *manualTimer) Stop() bool               { return true }

func TestADownloadFailsAfterSixtySilentSecondsHoweverLongItRuns(t *testing.T) {
	sentSome, silent := make(chan struct{}), make(chan struct{})
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = w.Write([]byte("0123"))
		w.(http.Flusher).Flush()
		if r.URL.Path == "/stalls" {
			close(sentSome)
			<-silent
			return
		}
		_, _ = w.Write([]byte("456789"))
	}))
	defer storage.Close()
	defer close(silent)

	timer := &manualTimer{}
	client := New("secret-token")
	client.newTimer = func(d time.Duration, f func()) silenceTimer {
		timer.started, timer.fire = d, f
		return timer
	}
	dir := t.TempDir()

	if _, err := client.download(context.Background(), storage.URL+"/whole", filepath.Join(dir, "whole")); err != nil {
		t.Fatal(err)
	}
	// Once for the answer's start, then for each read that brought bytes.
	if timer.started != 60*time.Second || timer.resets.Load() < 2 {
		t.Errorf("the timer started at %v and was reset %d times, want 60s and a reset whenever bytes arrive", timer.started, timer.resets.Load())
	}

	go func() {
		<-sentSome
		timer.fire()
	}()
	_, err := client.download(context.Background(), storage.URL+"/stalls", filepath.Join(dir, "stalled"))
	var failure *StorageError
	if !errors.As(err, &failure) || !failure.retryable() || !strings.Contains(err.Error(), "60 seconds") {
		t.Errorf("want a storage error for 60 silent seconds that is tried again, got %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("the folder holds %d files, want only the finished download", len(entries))
	}

	// A caller that gives up gets its own context error, not a storage error.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.download(ctx, storage.URL+"/whole", filepath.Join(dir, "cancelled")); !errors.Is(err, context.Canceled) {
		t.Errorf("want context.Canceled, got %v", err)
	}
}

func TestAFailedWriteIsNotRetriedAsAStorageFailure(t *testing.T) {
	failed := errors.New("no space left on device")
	w := &recordingWriter{to: writerFunc(func([]byte) (int, error) { return 0, failed })}
	if _, err := io.Copy(w, strings.NewReader("bytes")); !errors.Is(err, failed) || !errors.Is(w.err, failed) {
		t.Fatalf("the failed write was not recorded: %v, %v", err, w.err)
	}

	// The other side of the rule: a body cut short stays a storage failure.
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "10")
		_, _ = w.Write([]byte("0123"))
	}))
	defer storage.Close()
	_, err := New("secret-token").download(context.Background(), storage.URL+"/short", filepath.Join(t.TempDir(), "short"))
	if !errors.Is(err, ErrStorage) {
		t.Errorf("a short body must stay a storage failure, got %v", err)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestIncludeAsksForRelatedRecordsAndReadsThemTyped(t *testing.T) {
	var whole conformanceCase
	for _, c := range loadCases(t) {
		if c.ID == "uploads/whole-file" {
			whole = c
		}
	}
	var video struct{ Data map[string]json.RawMessage }
	last := whole.Exchanges[len(whole.Exchanges)-1].Response.JSON
	if err := json.Unmarshal(last, &video); err != nil {
		t.Fatal(err)
	}
	folderAttributes := `{"team_id":1,"created_by":null,"name":"Clips","created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-01T00:00:00Z"}`
	folder := func(id string) string {
		return `{"id":"` + id + `","type":"folders","attributes":` + folderAttributes + `}`
	}
	videoRecord := `{"id":"vid-1","type":"videos","attributes":` + string(video.Data["attributes"]) + `}`

	var query string
	client := testClient(func(r *http.Request) (*http.Response, error) {
		query = r.URL.RawQuery
		if strings.Contains(r.URL.Path, "/folders/") {
			return answer(200, nil, `{"data":{"id":"f-1","type":"folders","attributes":`+folderAttributes+`,
				"relationships":{"parent":{"data":{"id":"f-0","type":"folders"}},"subfolders":{"data":[{"id":"f-2","type":"folders"}]},"videos":{"data":[{"id":"vid-1","type":"videos"}]}}},
				"included":[`+folder("f-0")+`,`+folder("f-2")+`,`+videoRecord+`],"meta":{"subfolders_count":1,"videos_count":1}}`), nil
		}
		return answer(200, nil, `{"data":`+videoRecord+`,"included":[`+folder("f-1")+`,{"id":"x","type":"something-new","attributes":{}}]}`), nil
	})
	ctx := context.Background()

	got, err := client.Folders.Get(ctx, "f-1", FoldersGetParams{Include: []string{IncludeSubfolders, IncludeVideos}})
	if err != nil {
		t.Fatal(err)
	}
	if query != "include=subfolders%2Cvideos" {
		t.Errorf("the query is %q, want include=subfolders,videos", query)
	}
	if sub, videos := got.Subfolders(), got.Videos(); len(sub) != 1 || sub[0].ID != "f-2" || len(videos) != 1 || videos[0].ID != "vid-1" {
		t.Errorf("subfolders %+v and videos must be the related ones, not the parent", sub)
	}

	one, err := client.Videos.Get(ctx, "vid-1", VideosGetParams{Include: []string{IncludeFolder}})
	if err != nil {
		t.Fatal(err)
	}
	if in := one.IncludedFolder(); query != "include=folder" || in == nil || in.ID != "f-1" || len(one.Renditions()) != 0 {
		t.Errorf("query %q, folder %+v", query, in)
	}
	if _, err := client.Videos.Get(ctx, "vid-1", VideosGetParams{}); err != nil || query != "" {
		t.Errorf("without Include no query is sent, got %q (%v)", query, err)
	}
}

func TestAnExportKeyThatLeavesThroughASymbolicLinkIsRefused(t *testing.T) {
	destination, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(destination, "link")); err != nil {
		t.Skip("symbolic links are not available:", err)
	}
	base, _ := filepath.EvalSymlinks(destination)
	for _, key := range []string{"link/file.mp4", "link/deeper/file.mp4"} {
		if _, err := localPath(base, key); !errors.Is(err, ErrUnsafeExportKey) {
			t.Errorf("key %q: want an unsafe key error, got %v", key, err)
		}
	}
	if _, err := localPath(base, "inside/file.mp4"); err != nil {
		t.Errorf("a key inside the destination was refused: %v", err)
	}
}

func TestAnExportIntoARelativeFolderWritesEveryFile(t *testing.T) {
	object := func(key string) string {
		return `{"video_id":"v","kind":"source","type":null,"language":null,"key":"` + key + `","url":"https://storage.example.test/` + key + `"}`
	}
	manifest := `{"export":{"scope":"video","tiers":[],"expires_in_seconds":60},"counts":{"videos":1,"objects":2},"videos":[],"objects":[` + object("vid-1/a.mp4") + "," + object("vid-1/b.vtt") + `]}`
	client := testClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "storage.example.test" {
			return answer(200, nil, "bytes"), nil
		}
		return answer(200, nil, manifest), nil
	})
	t.Chdir(t.TempDir())
	result, err := client.Exports.Video(context.Background(), "vid-1", ".", ExportOptions{})
	if err != nil || len(result.DownloadedKeys) != 2 {
		t.Fatalf("want both files in the current folder, got %+v, %v", result, err)
	}
	if _, err := os.Stat(filepath.Join("vid-1", "b.vtt")); err != nil {
		t.Error(err)
	}
}

func TestAFailedUploadStillTellsItsSession(t *testing.T) {
	var whole conformanceCase
	for _, c := range loadCases(t) {
		if c.ID == "uploads/part-gives-up-after-three-tries" {
			whole = c
		}
	}
	script := &scriptedHTTP{exchanges: whole.Exchanges, keys: map[string]string{}}
	client := testClient(script.RoundTrip)
	file := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(file, []byte(whole.Files["clip.mp4"]), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := client.Uploads.Start(context.Background(), file, UploadOptions{})
	if !errors.Is(err, ErrStorage) || result == nil || result.Session.ID == "" || result.Video != nil {
		t.Errorf("want a storage error beside a result that names the session, got %+v, %v", result, err)
	}
}

func TestAKeyDroppedFromTheManifestReadAgainIsItsOwnError(t *testing.T) {
	manifest := func(objects string) string {
		return `{"export":{"scope":"video","tiers":[],"expires_in_seconds":60},"counts":{"videos":1,"objects":1},"videos":[],"objects":[` + objects + `]}`
	}
	reads := 0
	client := testClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "storage.example.test" {
			return answer(403, nil, ""), nil
		}
		reads++
		if reads == 1 {
			return answer(200, nil, manifest(`{"video_id":"v","kind":"source","type":null,"language":null,"key":"a.mp4","url":"https://storage.example.test/a.mp4"}`)), nil
		}
		return answer(200, nil, manifest("")), nil
	})
	_, err := client.Exports.Video(context.Background(), "vid-1", t.TempDir(), ExportOptions{})
	var missing *ExportObjectMissingError
	if !errors.As(err, &missing) || missing.Key != "a.mp4" || !errors.Is(err, ErrExportObjectMissing) {
		t.Errorf("want an ExportObjectMissingError for a.mp4, got %v", err)
	}
}

func TestAQuotaErrorCarriesTheCostEstimate(t *testing.T) {
	var spec struct {
		Components struct {
			Schemas struct {
				OperationCost struct{ Examples []json.RawMessage }
			}
		}
	}
	if err := json.Unmarshal(readFile(t, "openapi/v1.json"), &spec); err != nil {
		t.Fatal(err)
	}
	cost := `{"meters":[],"would_incur_overage":true,"would_cross_budget":true,"verdict":"blocked","reason":"over budget","estimated_cost":null}`
	if examples := spec.Components.Schemas.OperationCost.Examples; len(examples) > 0 {
		cost = string(examples[0])
	}
	body := `{"errors":[{"status":"402","code":"overage_budget_exceeded","title":"Over budget","meta":{"retryable":false,"remediation":"Raise the budget.","category":"quota"}}],"meta":{"cost":` + cost + `}}`
	client := testClient(func(r *http.Request) (*http.Response, error) { return answer(402, nil, body), nil })
	_, err := client.Videos.Reprocess(context.Background(), "vid-1")
	var apiError *APIError
	if !errors.As(err, &apiError) || apiError.Cost == nil || !errors.Is(err, ErrOverageBudgetExceeded) {
		t.Fatalf("want an overage error with its cost, got %v", err)
	}
	if errors.Is(err, ErrRateLimited) || apiError.Category != CategoryQuota {
		t.Errorf("the error matches the wrong kind or category: %+v", apiError)
	}
}

func TestDefaults(t *testing.T) {
	client := New("secret-token")
	if client.baseURL != "https://withlakeview.com/api/v1" {
		t.Errorf("default API address is %q", client.baseURL)
	}
	if client.api.Timeout != 8*time.Second || client.storage.Timeout != 300*time.Second {
		t.Errorf("time limits are %v and %v, want 8s and 300s", client.api.Timeout, client.storage.Timeout)
	}
	if client.downloads.Timeout != 0 || downloadSilence != 60*time.Second {
		t.Errorf("a download must have no limit on its whole time (got %v) and 60s of silence (got %v)", client.downloads.Timeout, downloadSilence)
	}
	// A caller's own limit on the whole transfer must not come back for downloads.
	if own := New("t", WithStorageHTTPClient(&http.Client{Timeout: time.Minute})); own.downloads.Timeout != 0 || own.storage.Timeout != time.Minute {
		t.Errorf("with the caller's client: downloads %v, uploads %v", own.downloads.Timeout, own.storage.Timeout)
	}
	if other := New("t", WithBaseURL("http://localhost:8000/api/v1/")); other.baseURL != "http://localhost:8000/api/v1" {
		t.Errorf("the set API address is %q", other.baseURL)
	}
}

func TestARealWaitStopsWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepFor(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("want context.Canceled, got %v", err)
	}
}

func TestWebhookHandler(t *testing.T) {
	const body = `{"event":"operation.succeeded","data":{}}`
	var c conformanceCase
	for _, candidate := range loadCases(t) {
		if candidate.ID == "webhooks/valid" {
			c = candidate
		}
	}
	if c.Body != body || c.Signature == nil {
		t.Fatal("the webhooks/valid case changed; update this test")
	}
	seen := ""
	handler := WebhookHandler(c.Secrets, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		read, _ := io.ReadAll(r.Body)
		seen = string(read)
	}))
	deliver := func(signature string) int {
		request := httptest.NewRequest(http.MethodPost, "/webhooks/lakeview", strings.NewReader(body))
		if signature != "" {
			request.Header.Set(SignatureHeader, signature)
		}
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder.Code
	}
	if status := deliver(*c.Signature); status != http.StatusOK || seen != body {
		t.Errorf("a signed delivery got %d and the handler read %q", status, seen)
	}
	seen = ""
	for _, signature := range []string{"", "00", strings.ToUpper(*c.Signature)} {
		if status := deliver(signature); status != http.StatusForbidden || seen != "" {
			t.Errorf("signature %q got %d, want 403 and the handler not called", signature, status)
		}
	}
}

func TestRequestEncoding(t *testing.T) {
	var got *http.Request
	var body []byte
	client := testClient(func(r *http.Request) (*http.Response, error) {
		got = r
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
		}
		return answer(500, nil, `{"errors":[{"code":"server_error","meta":{"retryable":false}}]}`), nil
	})
	ctx := context.Background()

	_, _ = client.Search.Query(ctx, SearchQueryParams{Q: "hello world", VideoIDs: []string{"a", "b"}, RelaxCap: Ptr(true)})
	if q := got.URL.Query(); q.Get("q") != "hello world" || len(q["video_ids[]"]) != 2 || q.Get("relax_cap") != "1" || q.Has("language") {
		t.Errorf("search query is %q", got.URL.RawQuery)
	}
	for range client.Videos.List(ctx, VideosListParams{CustomFields: map[string]string{"partner": "Acme"}, Status: Ptr(VideoStatusReady)}) {
	}
	if q := got.URL.Query(); q.Get("filter[custom_fields.partner]") != "Acme" || q.Get("filter[status]") != "ready" || q.Get("page") != "1" {
		t.Errorf("videos query is %q", got.URL.RawQuery)
	}

	_, _ = client.Screenings.Update(ctx, "s-1", ScreeningsUpdateParams{Title: Ptr("New"), Label: Null[string]()})
	if string(body) != `{"title":"New","label":null}` {
		t.Errorf("a field left out, one set to null and one set: body is %s", body)
	}

	_, _ = client.Videos.Update(ctx, "vid-1", VideosUpdateParams{Title: "New"})
	if string(body) != `{"title":"New","tags":[]}` {
		t.Errorf("a required list left nil must be sent as an empty list: body is %s", body)
	}

	_, _ = client.Videos.PreviewReprocess(ctx, "vid-1")
	if got.Header.Get("Prefer") != "dry-run" {
		t.Error("a preview must ask for a dry run")
	}
	_, _ = client.Videos.Reprocess(ctx, "vid-1")
	if got.Header.Get("Prefer") != "" {
		t.Error("only a preview may ask for a dry run")
	}

	_, _ = client.Assets.Attach(ctx, "vid-1", AssetsAttachParams{Language: "en", File: File{Name: "en.vtt", Content: strings.NewReader("WEBVTT")}})
	if !strings.HasPrefix(got.Header.Get("Content-Type"), "multipart/form-data; boundary=") ||
		!bytes.Contains(body, []byte(`name="file"; filename="en.vtt"`)) || !bytes.Contains(body, []byte("WEBVTT")) || !bytes.Contains(body, []byte(`name="language"`)) {
		t.Errorf("the captions upload is %s: %s", got.Header.Get("Content-Type"), body)
	}

	_, _ = testClientWithToken("", func(r *http.Request) (*http.Response, error) { got = r; return answer(204, nil, ""), nil }).TestAccounts.Create(ctx)
	if _, sent := got.Header["Authorization"]; sent {
		t.Error("a client without a token must send no Authorization header")
	}
}

func testClientWithToken(token string, handle roundTrip) *Client {
	return New(token, WithBaseURL("https://api.example.test/api/v1"), WithHTTPClient(&http.Client{Transport: handle}))
}

func TestAnswersReadIntoTypes(t *testing.T) {
	var d struct {
		Stages Dict[string] `json:"stages"`
	}
	if err := json.Unmarshal([]byte(`{"stages":[]}`), &d); err != nil || d.Stages == nil || len(d.Stages) != 0 {
		t.Errorf("an empty list must read as an empty Dict: %v %v", d.Stages, err)
	}
	if err := json.Unmarshal([]byte(`{"stages":{"transcode":"done"}}`), &d); err != nil || d.Stages["transcode"] != "done" {
		t.Errorf("an object must read as a Dict: %v %v", d.Stages, err)
	}

	attributes := `{"team_id":1,"created_by":null,"name":"Clips","created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-01T00:00:00Z"}`
	included := `{"data":{"id":"f-1","type":"folders","attributes":%s},"included":[{"id":"x","type":"something-new","attributes":{}},{"id":"f-0","type":"folders","attributes":%s}]}`
	var folder FolderDocument
	err := json.Unmarshal(fmt.Appendf(nil, included, attributes, attributes), &folder)
	if err != nil {
		t.Fatal(err)
	}
	if folder.ID != "f-1" || len(folder.Included) != 2 || folder.Included[0].Folder != nil || folder.Included[1].Folder == nil || folder.Included[1].Folder.ID != "f-0" {
		t.Errorf("included resources were read as %+v", folder.Included)
	}
}

func TestAPIRequestsNeverFollowARedirect(t *testing.T) {
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the redirect was followed")
	}))
	defer elsewhere.Close()
	var asked atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		status := http.StatusFound
		if r.Method != http.MethodGet {
			// A 307 tells a client to send the same write, body included, again.
			status = http.StatusTemporaryRedirect
		}
		http.Redirect(w, r, elsewhere.URL+r.URL.Path, status)
	}))
	defer api.Close()

	own := &http.Client{}
	base := WithBaseURL(api.URL + "/api/v1")
	for name, client := range map[string]*Client{"the default client": New("secret-token", base), "the caller's client": New("secret-token", base, WithHTTPClient(own))} {
		asked.Store(0)
		_, err := client.Videos.Get(context.Background(), "vid-1", VideosGetParams{})
		var read *APIError
		if !errors.As(err, &read) || read.Status != http.StatusFound {
			t.Errorf("%s, a read: want an API error with status 302, got %v", name, err)
		}
		_, err = client.Videos.Update(context.Background(), "vid-1", VideosUpdateParams{Title: "New"})
		var write *APIError
		if !errors.As(err, &write) || write.Status != http.StatusTemporaryRedirect {
			t.Errorf("%s, a write: want an API error with status 307, got %v", name, err)
		}
		if asked.Load() != 2 {
			t.Errorf("%s: the API was asked %d times, want once for each call", name, asked.Load())
		}
	}
	if own.CheckRedirect != nil {
		t.Error("the caller's own client was changed")
	}
}

func TestAnIDThatCannotNameOneResourceIsRefusedBeforeSending(t *testing.T) {
	sent := 0
	client := testClient(func(r *http.Request) (*http.Response, error) {
		sent++
		return answer(404, nil, notFound), nil
	})
	ctx := context.Background()
	for _, id := range []string{"", ".", ".."} {
		_, get := client.Videos.Get(ctx, id, VideosGetParams{})
		second := client.LiveStreams.RemoveRestreamDestination(ctx, "live-1", id)
		var viewers error
		for _, err := range client.Stats.Viewers(ctx, id, StatsViewersParams{}) {
			viewers = err
		}
		_, links := client.Folders.ShareLinks(ctx, id)
		for call, err := range map[string]error{"Videos.Get": get, "Videos.Delete": client.Videos.Delete(ctx, id), "the second id of a path": second,
			"Folders.ShareLinks": links, "Stats.Viewers": viewers} {
			var invalid *InvalidArgumentError
			if !errors.As(err, &invalid) || !errors.Is(err, ErrInvalidArgument) {
				t.Errorf("%s with the id %q: want an invalid argument error, got %v", call, id, err)
			}
		}
	}
	if sent != 0 {
		t.Fatalf("%d requests were sent for ids that cannot be ids", sent)
	}
	// An id with dots in it is an id like any other.
	if _, err := client.Videos.Get(ctx, "..a", VideosGetParams{}); !errors.Is(err, ErrResourceNotFound) || sent != 1 {
		t.Errorf("a usable id must be sent: %v after %d requests", err, sent)
	}
}

// requests records what a client sends and answers each request with a 500
// that is not retried, so a test reads one request for each call.
type requests struct {
	last *http.Request
	body string
	sent int
}

func (r *requests) client() *Client {
	return testClient(func(req *http.Request) (*http.Response, error) {
		r.last, r.body, r.sent = req, "", r.sent+1
		if req.Body != nil {
			body, _ := io.ReadAll(req.Body)
			r.body = string(body)
		}
		return answer(500, nil, `{"errors":[{"code":"server_error","meta":{"retryable":false}}]}`), nil
	})
}

func TestAnIDReadFromAnAnswerGoesIntoTheNextCallAsItIs(t *testing.T) {
	var video Video
	attributes := `{"team_id":1,"created_by":null,"title":"Intro","tags":[],"custom_fields":{},"not_matching_fields":[],"status":"ready","origin":"uploaded",
		"created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-01T00:00:00Z","folder_id":12,"field_schema_id":7}`
	if err := json.Unmarshal([]byte(`{"id":"vid-1","type":"videos","attributes":`+attributes+`}`), &video); err != nil {
		t.Fatal(err)
	}
	var folder Folder
	if err := json.Unmarshal([]byte(`{"id":"12","type":"folders","attributes":{"team_id":1,"created_by":null,"name":"Clips","parent_id":3,
		"created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-01T00:00:00Z"}}`), &folder); err != nil {
		t.Fatal(err)
	}
	if video.FolderID == nil || *video.FolderID != folder.ID || folder.ParentID == nil || *folder.ParentID != "3" || *video.FieldSchemaID != "7" {
		t.Fatalf("ids the API writes as numbers must read as strings: %v %v %v", video.FolderID, folder.ParentID, video.FieldSchemaID)
	}

	var r requests
	client, ctx := r.client(), context.Background()

	// A Video's folder_id names a Folder in a path and in a filter.
	_, _ = client.Folders.Get(ctx, *video.FolderID, FoldersGetParams{})
	if r.last.URL.Path != "/api/v1/folders/12" {
		t.Errorf("the path is %s", r.last.URL.Path)
	}
	for range client.Videos.List(ctx, VideosListParams{FolderID: Value(*video.FolderID)}) {
	}
	if got := r.last.URL.Query().Get("filter[folder_id]"); got != "12" {
		t.Errorf("filter[folder_id] is %q", got)
	}
	_, _ = client.Search.Query(ctx, SearchQueryParams{Q: "hello", FolderID: video.FolderID})
	if got := r.last.URL.Query().Get("folder_id"); got != "12" {
		t.Errorf("the search's folder_id is %q", got)
	}

	// A Folder's ID goes into a body, where the API wants a number.
	_, _ = client.Videos.MoveToFolder(ctx, video.ID, VideosMoveToFolderParams{FolderID: &folder.ID})
	if r.body != `{"folder_id":12}` {
		t.Errorf("moving into a Folder sent %s", r.body)
	}
	_, _ = client.Videos.MoveToFolder(ctx, video.ID, VideosMoveToFolderParams{})
	if r.body != `{"folder_id":null}` {
		t.Errorf("moving to the top level sent %s", r.body)
	}
	_, _ = client.Folders.Create(ctx, FoldersCreateParams{Name: "Inside", ParentID: Value(folder.ID)})
	if !sameJSON([]byte(r.body), []byte(`{"name":"Inside","parent_id":12}`)) {
		t.Errorf("a Folder inside another sent %s", r.body)
	}
	_, _ = client.Folders.Create(ctx, FoldersCreateParams{Name: "Top", ParentID: Null[string]()})
	if !sameJSON([]byte(r.body), []byte(`{"name":"Top","parent_id":null}`)) {
		t.Errorf("a Folder at the top level sent %s", r.body)
	}
	_, _ = client.Folders.Create(ctx, FoldersCreateParams{Name: "Plain"})
	if r.body != `{"name":"Plain"}` {
		t.Errorf("a Folder with no parent named sent %s", r.body)
	}
	_, _ = client.Videos.Create(ctx, VideosCreateParams{Title: "New", FieldSchemaID: video.FieldSchemaID})
	if !sameJSON([]byte(r.body), []byte(`{"title":"New","field_schema_id":7}`)) {
		t.Errorf("a Video with a Field Schema sent %s", r.body)
	}

	// An id that is no number cannot be one of these, and nothing is sent.
	before := r.sent
	for _, id := range []string{"abc", "", "012", "1.5", "-1"} {
		_, err := client.Videos.MoveToFolder(ctx, video.ID, VideosMoveToFolderParams{FolderID: &id})
		var invalid *InvalidArgumentError
		if !errors.As(err, &invalid) {
			t.Errorf("the Folder id %q: want an invalid argument error itself, got %#v", id, err)
		}
	}
	if r.sent != before {
		t.Errorf("%d requests were sent with ids that are no numbers", r.sent-before)
	}
}

func TestVideoFiltersTakeGoValues(t *testing.T) {
	var r requests
	client, ctx := r.client(), context.Background()

	for range client.Videos.List(ctx, VideosListParams{
		FolderID: Null[string](), IncludeSubfolders: true, NotMatchingFields: true, Tags: []string{"demo", "launch"},
		CustomFieldsMissing: []string{"partner", "region"}, Origin: []VideoOrigin{VideoOriginUploaded, VideoOriginImported},
	}) {
	}
	want := map[string]string{"filter[folder_id]": "null", "filter[include_subfolders]": "true", "filter[not_matching_fields]": "true",
		"filter[tags]": "demo,launch", "filter[custom_fields_missing]": "partner,region", "filter[origin]": "uploaded,imported", "page": "1"}
	got := map[string]string{}
	for name, values := range r.last.URL.Query() {
		got[name] = strings.Join(values, "|")
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("the query is %v, want %v", got, want)
	}

	for range client.Videos.List(ctx, VideosListParams{}) {
	}
	if query := r.last.URL.RawQuery; query != "page=1" {
		t.Errorf("filters left at their zero value must be left out: %q", query)
	}

	_, _ = client.Exports.ManifestForVideo(ctx, "vid-1", ExportsManifestForVideoParams{Tiers: []ExportTier{ExportTierRenditions, ExportTierAssets}})
	if tiers := r.last.URL.Query().Get("tiers"); tiers != "renditions,assets" {
		t.Errorf("tiers is %q", tiers)
	}

	for range client.Folders.TopLevel(ctx) {
	}
	if parent := r.last.URL.Query().Get("filter[parent_id]"); parent != "null" {
		t.Errorf("the top level asks for filter[parent_id]=%q", parent)
	}
	for range client.Folders.Inside(ctx, "12") {
	}
	if parent := r.last.URL.Query().Get("filter[parent_id]"); parent != "12" {
		t.Errorf("inside a Folder asks for filter[parent_id]=%q", parent)
	}
}

func TestAStatusComparesWithItsConstantAndANewOneIsKept(t *testing.T) {
	record := func(status string) []byte {
		return []byte(`{"id":"vid-1","type":"videos","attributes":{"team_id":1,"created_by":{"type":"api_key","id":4},"title":"Intro","tags":[],
			"custom_fields":{},"not_matching_fields":[],"status":"` + status + `","origin":"live","created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-01T00:00:00Z"}}`)
	}
	var video Video
	if err := json.Unmarshal(record("ready"), &video); err != nil {
		t.Fatal(err)
	}
	if video.Status != VideoStatusReady || video.Origin != VideoOriginLive || video.CreatedBy.Type != CreatedByTypeAPIKey {
		t.Errorf("status %q, origin %q and maker %q must equal their constants", video.Status, video.Origin, video.CreatedBy.Type)
	}
	if err := json.Unmarshal(record("held_for_review"), &video); err != nil || video.Status != "held_for_review" {
		t.Errorf("a status this version does not know must be read as it is: %q, %v", video.Status, err)
	}
}

func TestAValidationErrorNamesEveryFieldThatFailed(t *testing.T) {
	body := `{"errors":[
		{"status":"422","code":"validation_failed","title":"Invalid","detail":"The title field is required.","source":{"pointer":"/title"},"meta":{"retryable":false,"remediation":"","category":"invalid_request"}},
		{"status":"422","code":"validation_failed","title":"Invalid","detail":"The selected status is invalid.","source":{"parameter":"filter[status]"},"meta":{"retryable":false,"remediation":"","category":"invalid_request"}}]}`
	client := testClient(func(*http.Request) (*http.Response, error) { return answer(422, nil, body), nil })
	_, err := client.Videos.Create(context.Background(), VideosCreateParams{})
	var apiError *APIError
	if !errors.As(err, &apiError) || !errors.Is(err, ErrValidationFailed) {
		t.Fatalf("want a validation error, got %v", err)
	}
	want := []APIErrorEntry{
		{Code: "validation_failed", Title: "Invalid", Detail: "The title field is required.", Pointer: "/title"},
		{Code: "validation_failed", Title: "Invalid", Detail: "The selected status is invalid.", Parameter: "filter[status]"},
	}
	if fmt.Sprint(apiError.Errors) != fmt.Sprint(want) || apiError.Detail != want[0].Detail {
		t.Errorf("Errors = %+v, want %+v", apiError.Errors, want)
	}
}

func TestAWaitThatMayNotPollIsRefused(t *testing.T) {
	var r requests
	client, ctx := r.client(), context.Background()
	for _, polls := range []int{0, -1} {
		if _, err := client.Operations.Wait(ctx, "op-1", WithMaxPolls(polls)); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("WithMaxPolls(%d): want an invalid argument error, got %v", polls, err)
		}
	}
	if _, err := client.Exports.Library(ctx, t.TempDir(), ExportOptions{MaxPolls: -1}); !errors.Is(err, ErrInvalidArgument) {
		t.Errorf("ExportOptions.MaxPolls of -1: want an invalid argument error, got %v", err)
	}
	if r.sent != 0 {
		t.Fatalf("%d requests were sent by waits that may not poll", r.sent)
	}
	if _, err := client.Operations.Wait(ctx, "op-1", WithMaxPolls(1)); !errors.Is(err, ErrServerError) || r.sent != 1 {
		t.Errorf("one poll must be allowed: %v after %d requests", err, r.sent)
	}
}

func TestTheCallersOwnIdempotencyKey(t *testing.T) {
	var r requests
	client, ctx := r.client(), context.Background()

	_, _ = client.LiveStreams.Reserve(ctx, LiveStreamsReserveParams{Title: "Town hall", IdempotencyKey: "order-17"})
	if key := r.last.Header.Get("Idempotency-Key"); key != "order-17" || strings.Contains(r.body, "order-17") {
		t.Errorf("Reserve sent the key %q and the body %s", key, r.body)
	}
	_, _ = client.Screenings.Create(ctx, ScreeningsCreateParams{Title: "Premiere", IdempotencyKey: "order-18"})
	if key := r.last.Header.Get("Idempotency-Key"); key != "order-18" || strings.Contains(r.body, "order-18") {
		t.Errorf("Screenings.Create sent the key %q and the body %s", key, r.body)
	}
	_, _ = client.LiveStreams.Reserve(ctx, LiveStreamsReserveParams{Title: "Town hall"})
	if key := r.last.Header.Get("Idempotency-Key"); len(key) != 36 {
		t.Errorf("without the caller's key a fresh one is sent, got %q", key)
	}

	before := r.sent
	_, err := client.LiveStreams.Reserve(ctx, LiveStreamsReserveParams{Title: "Town hall", IdempotencyKey: "order\n17"})
	if !errors.Is(err, ErrInvalidArgument) || r.sent != before {
		t.Errorf("a key that cannot be a header: want an invalid argument error and nothing sent, got %v", err)
	}
}

func TestEveryAPIRequestNamesTheSDKAndItsVersion(t *testing.T) {
	var r requests
	_, _ = r.client().Videos.Get(context.Background(), "vid-1", VideosGetParams{})
	if agent := r.last.Header.Get("User-Agent"); agent != "lakeview-go-sdk/"+Version {
		t.Errorf("User-Agent is %q", agent)
	}
	// The changelog's newest entry is the version the code names.
	newest := regexp.MustCompile(`(?m)^## \[([^\]]+)\]`).FindSubmatch(readFile(t, "CHANGELOG.md"))
	if newest == nil || string(newest[1]) != Version {
		t.Errorf("CHANGELOG.md's newest entry is %q, Version is %q", newest, Version)
	}
}

func TestOneUnsafeKeyStopsTheWholeExportBeforeAnyDownload(t *testing.T) {
	object := func(key string) string {
		return `{"video_id":"v","kind":"source","type":null,"language":null,"key":"` + key + `","url":"https://storage.example.test/object"}`
	}
	manifest := `{"export":{"scope":"video","tiers":[],"expires_in_seconds":60},"counts":{"videos":1,"objects":2},"videos":[],"objects":[` + object("vid-1/a.mp4") + "," + object("../b.mp4") + `]}`
	manifests, downloads := 0, 0
	client := testClient(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "storage.example.test" {
			downloads++
			return answer(200, nil, "bytes"), nil
		}
		manifests++
		return answer(200, nil, manifest), nil
	})
	destination := t.TempDir()
	_, err := client.Exports.Video(context.Background(), "vid-1", destination, ExportOptions{})
	var unsafe *UnsafeExportKeyError
	if !errors.As(err, &unsafe) || unsafe.Key != "../b.mp4" || manifests != 1 {
		t.Fatalf("want an unsafe key error for ../b.mp4 after one manifest, got %v after %d", err, manifests)
	}
	if entries, _ := os.ReadDir(destination); downloads != 0 || len(entries) != 0 {
		t.Errorf("%d objects were fetched and %d entries written before the unsafe key was found", downloads, len(entries))
	}
}

func TestATraceIDThatIsNotAULIDIsRefusedBeforeSending(t *testing.T) {
	var r requests
	client := r.client()
	for _, id := range []string{"checkout-7f3a", "01JQ8Z5K3V9X2M4N6P8R0T1W3", "81JQ8Z5K3V9X2M4N6P8R0T1W3Y", "01JQ8Z5K3V9X2M4N6P8R0T1W3U", "01JQ8Z5K3V9X2M4N6P8R0T1W\n3"} {
		ctx := WithTraceID(context.Background(), id)
		err := client.Videos.Delete(ctx, "vid-1")
		var invalid *InvalidArgumentError
		if !errors.As(err, &invalid) || strings.Contains(err.Error(), "\n") {
			t.Errorf("the trace id %q: want an invalid argument error on one line, got %v", id, err)
		}
		for _, err := range client.Videos.List(ctx, VideosListParams{}) {
			if !errors.Is(err, ErrInvalidArgument) {
				t.Errorf("the trace id %q on a list: want an invalid argument error, got %v", id, err)
			}
		}
	}
	if r.sent != 0 {
		t.Fatalf("%d requests were sent with trace ids Lakeview would replace", r.sent)
	}
	_ = client.Videos.Delete(WithTraceID(context.Background(), "01JQ8Z5K3V9X2M4N6P8R0T1W3Y"), "vid-1")
	if r.sent != 1 || r.last.Header.Get(TraceIDHeader) != "01JQ8Z5K3V9X2M4N6P8R0T1W3Y" {
		t.Errorf("a ULID must be sent as it is: %d requests", r.sent)
	}
}

func TestAListAnswerThatIsNoListIsAMissingField(t *testing.T) {
	client := testClient(func(*http.Request) (*http.Response, error) {
		return answer(200, nil, `{"data":{"id":"vid-1"},"meta":{"last_page":1,"total":1,"next_cursor":null}}`), nil
	})
	ctx := context.Background()
	var pages, cursor error
	for _, err := range client.Videos.List(ctx, VideosListParams{}) {
		pages = err
	}
	for _, err := range client.Stats.DailyRows(ctx, StatsDailyRowsParams{}) {
		cursor = err
	}
	_, plain := client.Videos.Renditions(ctx, "vid-1")
	_, page := client.Videos.Page(ctx, VideosListParams{}, 1)
	for call, err := range map[string]error{"a page-numbered list": pages, "a cursor list": cursor, "a plain list": plain, "one page": page} {
		var missing *MissingFieldError
		if !errors.As(err, &missing) || missing.Field != "data" || missing.Status != 200 || !errors.Is(err, ErrMissingField) {
			t.Errorf("%s: want a missing field error for data with status 200, got %v", call, err)
		}
	}
}

func TestAFolderIDThatIsNoNumberStopsAnUploadBeforeItStarts(t *testing.T) {
	var r requests
	client, ctx := r.client(), context.Background()
	file := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(file, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	options := UploadOptions{FolderID: "fld_12"}
	_, start := client.Uploads.Start(ctx, file, options)
	_, resume := client.Uploads.Resume(ctx, "up-1", file, options)
	for call, err := range map[string]error{"Start": start, "Resume": resume} {
		var invalid *InvalidArgumentError
		if !errors.As(err, &invalid) {
			t.Errorf("Uploads.%s: want an invalid argument error, got %v", call, err)
		}
	}
	if r.sent != 0 {
		t.Fatalf("%d requests were sent for an upload that could never be finalized", r.sent)
	}
	if _, err := client.Uploads.Start(ctx, file, UploadOptions{FolderID: "12"}); !errors.Is(err, ErrServerError) || r.sent != 1 {
		t.Errorf("a Folder's id must let the upload start: %v after %d requests", err, r.sent)
	}
}

func TestAnErrorEntryWithAnOddSourceKeepsItsCode(t *testing.T) {
	body := `{"errors":[{"status":"429","code":"rate_limited","title":"Slow down","source":[],"meta":{"retryable":false,"retry_after_seconds":30,"category":"rate_limit"}}]}`
	client := testClient(func(*http.Request) (*http.Response, error) { return answer(429, nil, body), nil })
	_, err := client.Videos.Get(context.Background(), "vid-1", VideosGetParams{})
	var apiError *APIError
	if !errors.As(err, &apiError) || !errors.Is(err, ErrRateLimited) || apiError.RetryAfterSeconds == nil || *apiError.RetryAfterSeconds != 30 {
		t.Fatalf("want a rate limit error with its wait, got %+v", err)
	}
	if len(apiError.Errors) != 1 || apiError.Errors[0].Code != "rate_limited" || apiError.Errors[0].Pointer != "" {
		t.Errorf("Errors = %+v", apiError.Errors)
	}
}

func TestACreatedLiveEventIsTheEventWithItsIngestOnlyWhenSent(t *testing.T) {
	event := `{"id":"lev-1","type":"live-events","attributes":{"title":"Launch","source":"%s","state":"scheduled","scheduled_start_at":"2026-12-20T15:00:00.000000Z","timezone":"UTC","went_live_at":null,"ended_at":null,"page_url":"https://media.example.test/live/r/lev-1","live_stream_id":"ls-1","replay_video_id":null}}`
	for _, tc := range []struct{ source, meta string }{
		{"encoder", `,"meta":{"ingest":{"server_url":"rtmps://ingest.example.test/live","stream_key":"sk-1"}}`},
		{"studio", ``},
	} {
		body := `{"data":` + fmt.Sprintf(event, tc.source) + tc.meta + `}`
		client := testClient(func(*http.Request) (*http.Response, error) { return answer(201, nil, body), nil })
		created, err := client.LiveEvents.Create(context.Background(), LiveEventsCreateParams{Source: BroadcastSource(tc.source), Title: "Launch", ScheduledStartAt: "2026-12-20T15:00:00Z"})
		if err != nil {
			t.Fatal(err)
		}
		if created.ID != "lev-1" || created.Title != "Launch" {
			t.Errorf("%s: the event was read as %+v", tc.source, created.LiveEvent)
		}
		switch {
		case tc.meta == "" && created.Meta != nil:
			t.Errorf("%s: an answer without meta must leave Meta nil, got %+v", tc.source, created.Meta)
		case tc.meta != "" && (created.Meta == nil || created.Meta.Ingest.StreamKey != "sk-1"):
			t.Errorf("%s: the ingest details were read as %+v", tc.source, created.Meta)
		}
	}
}
