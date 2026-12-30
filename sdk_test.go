package lakeview

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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

func TestAKeyOfTheCallersOwnThatCannotBeSentIsRefusedBeforeSending(t *testing.T) {
	sent := 0
	client := testClient(func(*http.Request) (*http.Response, error) {
		sent++
		return answer(204, nil, ""), nil
	})
	for _, key := range []string{"", "  ", "a\nb", "clé", strings.Repeat("k", 256)} {
		if err := client.Videos.Delete(WithIdempotencyKey(context.Background(), key), "vid-1"); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("the key %q gave %v, want ErrInvalidArgument", key, err)
		}
	}
	if sent != 0 {
		t.Errorf("%d requests were sent", sent)
	}
	if err := client.Videos.Delete(WithIdempotencyKey(context.Background(), strings.Repeat("k", 255)), "vid-1"); err != nil || sent != 1 {
		t.Errorf("a key of 255 characters gave %v after %d requests", err, sent)
	}
}

// An upload is two writes, and the API refuses one key for two different ones.
func TestAnUploadTakesNoKeyOfTheCallersOwn(t *testing.T) {
	client := testClient(func(*http.Request) (*http.Response, error) {
		t.Error("a request was sent")
		return answer(500, nil, ""), nil
	})
	file := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(file, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := WithIdempotencyKey(context.Background(), "my-key")
	_, start := client.Uploads.Start(ctx, file, VideoMimeTypeVideoMp4, UploadOptions{})
	_, resume := client.Uploads.Resume(ctx, "u-1", file, UploadOptions{})
	_, track := client.AudioTracks.Upload(ctx, "vid-1", file, AudioTrackMimeTypeAudioMpeg, 142)
	for name, err := range map[string]error{"Start": start, "Resume": resume, "AudioTracks.Upload": track} {
		if !errors.Is(err, ErrInvalidArgument) || !strings.Contains(err.Error(), "one key") {
			t.Errorf("%s gave %v", name, err)
		}
	}
}

func TestAnAPIErrorCarriesTheTraceID(t *testing.T) {
	header := map[string]string{"X-Trace-Id": "from-the-server"}
	var sent []string
	client := testClient(func(r *http.Request) (*http.Response, error) {
		sent = append(sent, r.Header.Get("X-Trace-Id"))
		return answer(404, header, notFound), nil
	})
	_, err := client.Videos.Get(context.Background(), "vid-1", VideosGetParams{})
	var apiError *Error
	if !errors.As(err, &apiError) || apiError.TraceID != "from-the-server" || !strings.Contains(err.Error(), "from-the-server") {
		t.Errorf("want the server's trace id on the error and in its message, got %v", err)
	}
	if len(sent) != 1 || sent[0] != "" {
		t.Errorf("the SDK sends no trace id of its own, got %q", sent)
	}
}

func TestTheTokenAndSignaturesStayOutOfOutput(t *testing.T) {
	const signature = "X-Amz-Signature=very-secret"
	var session json.RawMessage
	for _, c := range loadCases(t) {
		if c.ID == "uploads/part-gives-up-after-three-tries" {
			session = json.RawMessage(strings.ReplaceAll(string(c.Exchanges[0].Response.JSON), "X-Amz-Signature=sig-1", signature))
		}
	}
	file := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(file, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	fail := false
	client := testClient(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "storage.example.test" && fail:
			return nil, fmt.Errorf("Put %q: connection refused", r.URL.String())
		case r.URL.Host == "storage.example.test":
			return answer(404, nil, ""), nil
		case strings.HasSuffix(r.URL.Path, "/uploads"):
			return answer(201, nil, string(session)), nil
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
		_, err = client.Uploads.Start(ctx, file, VideoMimeTypeVideoMp4, UploadOptions{})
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
		_, err := client.putPart(context.Background(), storage.URL+"/object", strings.NewReader("x"), 0, 1)
		var failure *Error
		if !errors.As(err, &failure) || failure.Status != http.StatusTemporaryRedirect {
			t.Errorf("want a storage error with status 307, got %v", err)
		}
	}
}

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
	folderAttributes := `{"team_id":"1","created_by":null,"name":"Clips","created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-01T00:00:00Z"}`
	folder := func(id string) string {
		return `{"id":"` + id + `","type":"folders","attributes":` + folderAttributes + `}`
	}
	videoRecord := `{"id":"vid-1","type":"videos","attributes":` + string(video.Data["attributes"]) + `,"meta":{"available_actions":["show_video"]}}`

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

	got, err := client.Folders.Get(ctx, "f-1", FoldersGetParams{Include: []FolderInclude{FolderIncludeSubfolders, FolderIncludeVideos}})
	if err != nil {
		t.Fatal(err)
	}
	if query != "include=subfolders%2Cvideos" {
		t.Errorf("the query is %q, want include=subfolders,videos", query)
	}
	if in := got.Included; len(in) != 3 || in[1].Folder == nil || in[1].Folder.ID != "f-2" || in[2].Video == nil || in[2].Video.ID != "vid-1" {
		t.Errorf("the included records were read as %+v", in)
	}

	one, err := client.Videos.Get(ctx, "vid-1", VideosGetParams{Include: []VideoInclude{VideoIncludeFolder}})
	if err != nil {
		t.Fatal(err)
	}
	if in := one.Included; query != "include=folder" || len(in) != 2 || in[0].Folder == nil || in[0].Folder.ID != "f-1" || in[1] != (Included{}) {
		t.Errorf("query %q, folder %+v", query, in)
	}
	if _, err := client.Videos.Get(ctx, "vid-1", VideosGetParams{}); err != nil || query != "" {
		t.Errorf("without Include no query is sent, got %q (%v)", query, err)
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
	result, err := client.Uploads.Start(context.Background(), file, VideoMimeTypeVideoMp4, UploadOptions{})
	if !errors.Is(err, ErrStorage) || result == nil || result.Session.ID == "" || result.Video != nil {
		t.Errorf("want a storage error beside a result that names the session, got %+v, %v", result, err)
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
	_, err := client.Videos.Reprocess(context.Background(), "vid-1", VideosReprocessParams{})
	var apiError *Error
	if !errors.As(err, &apiError) || apiError.Cost == nil || !errors.Is(err, ErrOverageBudgetExceeded) {
		t.Fatalf("want an overage error with its cost, got %v", err)
	}
	if errors.Is(err, ErrRateLimited) || apiError.Category != CategoryQuota {
		t.Errorf("the error matches the wrong kind or category: %+v", apiError)
	}
}

func TestRequireTimestampOverridesAllowMissingTimestamp(t *testing.T) {
	body := []byte(`{"event":"video.created"}`)
	secrets := []string{"s3cret"}
	mac := hmac.New(sha256.New, []byte(secrets[0]))
	mac.Write(body)
	header := http.Header{}
	header.Set(SignatureHeader, hex.EncodeToString(mac.Sum(nil)))

	if !VerifyWebhookSignature(secrets, body, header.Get(SignatureHeader)) {
		t.Fatal("the body signature is invalid")
	}
	check := WebhookCheck{AllowMissingTimestamp: true, RequireTimestamp: true}
	if VerifyWebhook(secrets, body, header, check) {
		t.Error("a body-only delivery passed with both options set")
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
	if other := New("t", WithBaseURL("http://localhost:8000/api/v1/")); other.baseURL != "http://localhost:8000/api/v1" {
		t.Errorf("the set API address is %q", other.baseURL)
	}
}

func TestAnEventFileGoesUpWholeOnEveryTry(t *testing.T) {
	file := `{"id":"file-1","type":"event-files","attributes":{"live_event_id":"event-1","name":"slides.pdf","size_bytes":10,"guest_name":null,"is_shared":false,"shared_at":null,"opens_count":0}}`
	var tries, bodies []string
	client := testClient(func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		tries, bodies = append(tries, r.Method+" "+r.URL.Path), append(bodies, string(body))
		if len(tries) == 1 {
			return answer(503, nil, `{"errors":[{"status":"503","code":"event_file_check_unavailable","meta":{"retryable":true}}]}`), nil
		}
		return answer(200, nil, `{"data":`+file+`}`), nil
	})
	pdf := func() File { return File{Name: "slides.pdf", Content: strings.NewReader("%PDF-1.4 a")} }

	added, err := client.LiveEvents.AddFile(context.Background(), "event-1", LiveEventsAddFileParams{File: pdf()})
	if err != nil || added.Name != "slides.pdf" {
		t.Fatalf("got %+v, %v", added, err)
	}
	if _, err := client.LiveEvents.ReplaceFile(context.Background(), "event-1", added.ID, LiveEventsReplaceFileParams{File: pdf()}); err != nil {
		t.Fatal(err)
	}

	if len(tries) != 3 || !strings.HasPrefix(tries[1], "POST ") || !strings.HasPrefix(tries[2], "PUT ") {
		t.Fatalf("sent %v", tries)
	}
	for _, body := range bodies {
		if !strings.Contains(body, `name="file"; filename="slides.pdf"`) || !strings.Contains(body, "%PDF-1.4 a") {
			t.Errorf("a try did not carry the whole file: %s", body)
		}
	}
}

func TestARequestWithAFileHasMoreTime(t *testing.T) {
	withFile := &request{method: http.MethodPost, path: "/live-events/event-1/files", contentType: "multipart/form-data; boundary=b"}
	client := New("t")
	if json, file := client.httpClientFor(&request{method: http.MethodGet, path: "/videos/vid-1"}), client.httpClientFor(withFile); json.Timeout != 8*time.Second || file.Timeout != 300*time.Second {
		t.Errorf("time limits are %v and %v, want 8s and 300s", json.Timeout, file.Timeout)
	}
	own := New("t", WithHTTPClient(&http.Client{Timeout: time.Minute}))
	if limit := own.httpClientFor(withFile).Timeout; limit != time.Minute {
		t.Errorf("a caller's own client got the time limit %v", limit)
	}
}

func TestWritesAndExportsAllowThirtySecondsButOtherReadsAllowEight(t *testing.T) {
	video := `{"data":{"id":"vid-1","type":"videos","attributes":{"team_id":"1","created_by":{"type":"api_key","id":"4"},"title":"Intro","tags":[],
		"custom_fields":{},"not_matching_fields":[],"status":"pending","origin":"uploaded","search_listing":false,"search_markup":null,"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"},"meta":{"available_actions":[]}}}`
	asked := 0
	want := 30 * time.Second
	// Lakeview needs 25 seconds for every answer, so a try with less time gets none.
	slow := roundTrip(func(r *http.Request) (*http.Response, error) {
		asked++
		deadline, limited := r.Context().Deadline()
		if left := time.Until(deadline); !limited || left > want || left < want-time.Second {
			t.Errorf("%s %s has %v left, want %v", r.Method, r.URL.Path, left, want)
		}
		if time.Until(deadline) < 25*time.Second {
			return nil, context.DeadlineExceeded
		}
		return answer(200, nil, video), nil
	})
	// The default client, so its own time limits hold. Only what sends the request is replaced.
	client := New("t")
	client.api.Transport, client.apiLong.Transport = slow, slow
	client.sleep = func(context.Context, time.Duration) error { return nil }

	finalized, err := client.Uploads.Finalize(context.Background(), "u-1", UploadsFinalizeParams{Parts: []UploadsFinalizeParamsPart{{PartNumber: 1, ETag: `"a"`}}})
	if err != nil || finalized.ID != "vid-1" || asked != 1 {
		t.Errorf("finalize gave %v after %d tries, want the Video on the first", err, asked)
	}
	// The answer is no Audio Track, so reading it may fail. That it arrived on the first try is the point.
	asked = 0
	if _, err := client.AudioTracks.FinalizeUpload(context.Background(), "vid-1", "u-2", AudioTracksFinalizeUploadParams{}); errors.Is(err, ErrTransport) || asked != 1 {
		t.Errorf("the finalize of an audio track gave %v after %d tries, want an answer on the first", err, asked)
	}
	asked = 0
	if _, err := client.Videos.ReplaceSource(context.Background(), "vid-1", VideosReplaceSourceParams{UploadSessionID: "u-3"}); errors.Is(err, ErrTransport) || asked != 1 {
		t.Errorf("replacing the Source gave %v after %d tries, want an answer on the first", err, asked)
	}
	ctx := context.Background()
	asked = 0
	_ = client.Videos.Delete(ctx, "vid-1")
	_, _ = client.Exports.ManifestForVideo(ctx, "vid-1", ExportsManifestForVideoParams{Tiers: []ExportTier{ExportTierRenditions}})
	_, _ = client.Exports.Get(ctx, "exp-1")
	if asked != 3 {
		t.Errorf("delete and both Export reads took %d tries, want one each", asked)
	}
	want = 8 * time.Second
	asked = 0
	if _, err := client.Videos.Get(ctx, "vid-1", VideosGetParams{}); !errors.Is(err, ErrTransport) || asked != 3 {
		t.Errorf("another call gave %v after %d tries, want ErrTransport after 3", err, asked)
	}
}

func TestACallersOwnTimeLimitHoldsForAFinalizeCall(t *testing.T) {
	own := New("t", WithHTTPClient(&http.Client{Timeout: 5 * time.Second}))
	if limit := own.httpClientFor(&request{method: http.MethodPost, path: "/uploads/u-1/finalize"}).Timeout; limit != 5*time.Second {
		t.Errorf("a caller's own client got the time limit %v", limit)
	}
}

func TestARealWaitStopsWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepFor(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("want context.Canceled, got %v", err)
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
	for range client.Videos.List(ctx, VideosListParams{CustomFields: map[string]string{"partner": "Acme"}, Status: Ptr("ready")}) {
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

	_, _ = client.Videos.ReprocessDryRun(ctx, "vid-1", VideosReprocessParams{})
	if got.Header.Get("Prefer") != "dry-run" {
		t.Error("a dry run must ask for one")
	}
	_, _ = client.Videos.Reprocess(ctx, "vid-1", VideosReprocessParams{})
	if got.Header.Get("Prefer") != "" {
		t.Error("only a dry run may ask for one")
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
	attributes := `{"team_id":"1","created_by":null,"name":"Clips","created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-01T00:00:00Z"}`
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
		var read *Error
		if !errors.As(err, &read) || read.Status != http.StatusFound {
			t.Errorf("%s, a read: want an API error with status 302, got %v", name, err)
		}
		_, err = client.Videos.Update(context.Background(), "vid-1", VideosUpdateParams{Title: "New"})
		var write *Error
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
			var invalid *Error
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

	for range client.Videos.List(ctx, VideosListParams{Tags: []string{}}) {
	}
	if query := r.last.URL.RawQuery; query != "page=1" {
		t.Errorf("filters left at their zero value must be left out: %q", query)
	}

	_, _ = client.Exports.ManifestForVideo(ctx, "vid-1", ExportsManifestForVideoParams{Tiers: []ExportTier{ExportTierRenditions, ExportTierAssets}})
	if tiers := r.last.URL.Query().Get("tiers"); tiers != "renditions,assets" {
		t.Errorf("tiers is %q", tiers)
	}

	for range client.Folders.List(ctx, FoldersListParams{ParentID: Null[string]()}) {
	}
	if parent := r.last.URL.Query().Get("filter[parent_id]"); parent != "null" {
		t.Errorf("the top level asks for filter[parent_id]=%q", parent)
	}
}

func TestAStatusComparesWithItsConstantAndANewOneIsKept(t *testing.T) {
	record := func(status string) []byte {
		return []byte(`{"id":"vid-1","type":"videos","attributes":{"team_id":"1","created_by":{"type":"api_key","id":"4"},"title":"Intro","tags":[],
			"custom_fields":{},"not_matching_fields":[],"status":"` + status + `","origin":"live","search_listing":false,"search_markup":null,"created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-01T00:00:00Z"},"meta":{"available_actions":[]}}`)
	}
	var video Video
	if err := json.Unmarshal(record("ready"), &video); err != nil {
		t.Fatal(err)
	}
	if video.Status != VideoStatusReady || video.Origin != VideoOriginLive || video.CreatedBy.Type != MakerTypeAPIKey {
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
	var apiError *Error
	if !errors.As(err, &apiError) || !errors.Is(err, ErrValidationFailed) {
		t.Fatalf("want a validation error, got %v", err)
	}
	want := []ErrorEntry{
		{Code: "validation_failed", Title: "Invalid", Detail: "The title field is required.", Pointer: "/title"},
		{Code: "validation_failed", Title: "Invalid", Detail: "The selected status is invalid.", Parameter: "filter[status]"},
	}
	if fmt.Sprint(apiError.Errors) != fmt.Sprint(want) || apiError.Detail != want[0].Detail {
		t.Errorf("Errors = %+v, want %+v", apiError.Errors, want)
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
	_, page := client.Videos.ListPage(ctx, VideosListParams{}, 1)
	for call, err := range map[string]error{"a page-numbered list": pages, "a cursor list": cursor, "a plain list": plain, "one page": page} {
		var missing *Error
		if !errors.As(err, &missing) || missing.Field != "data" || missing.Status != 200 || !errors.Is(err, ErrMissingField) {
			t.Errorf("%s: want a missing field error for data with status 200, got %v", call, err)
		}
	}
}

func TestRetryAddsLongServerWaitsToBackoff(t *testing.T) {
	for _, tc := range []struct {
		name   string
		header map[string]string
		body   string
		wait   time.Duration
	}{
		{"Retry-After", map[string]string{"Retry-After": "45"}, `{"errors":[{"code":"rate_limited"}]}`, 45 * time.Second},
		{"retry_after_seconds capped at 300", nil, `{"errors":[{"code":"rate_limited","meta":{"retryable":true,"retry_after_seconds":1000}}]}`, 300 * time.Second},
		{"retry_after_seconds of 9000000000", nil, `{"errors":[{"code":"rate_limited","meta":{"retryable":true,"retry_after_seconds":9000000000}}]}`, 300 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tries := 0
			var slept time.Duration
			client := testClient(func(*http.Request) (*http.Response, error) {
				tries++
				if tries == 1 {
					return answer(429, tc.header, tc.body), nil
				}
				if want := tc.wait + 250*time.Millisecond; slept != want {
					t.Errorf("slept %v before retry, want %v", slept, want)
				}
				return answer(204, nil, ""), nil
			})
			client.jitter = func() time.Duration { return 0 }
			client.sleep = func(_ context.Context, d time.Duration) error {
				slept += d
				return nil
			}
			if err := client.Videos.Delete(t.Context(), "vid-1"); err != nil || tries != 2 {
				t.Fatalf("got %d tries and error %v, want success on second try", tries, err)
			}
		})
	}
}

func TestAnErrorEntryWithAnOddSourceKeepsItsCode(t *testing.T) {
	body := `{"errors":[{"status":"429","code":"rate_limited","title":"Slow down","source":[],"meta":{"retryable":false,"retry_after_seconds":30,"category":"rate_limit"}}]}`
	client := testClient(func(*http.Request) (*http.Response, error) { return answer(429, nil, body), nil })
	_, err := client.Videos.Get(context.Background(), "vid-1", VideosGetParams{})
	var apiError *Error
	if !errors.As(err, &apiError) || !errors.Is(err, ErrRateLimited) || apiError.RetryAfterSeconds == nil || *apiError.RetryAfterSeconds != 30 {
		t.Fatalf("want a rate limit error with its wait, got %+v", err)
	}
	if len(apiError.Errors) != 1 || apiError.Errors[0].Code != "rate_limited" || apiError.Errors[0].Pointer != "" {
		t.Errorf("Errors = %+v", apiError.Errors)
	}
}

func TestACreatedLiveEventIsTheEventWithItsIngestOnlyWhenSent(t *testing.T) {
	event := `{"data":{"id":"lev-1","type":"live-events","attributes":{"title":"Launch","source":"%s","state":"scheduled","scheduled_start_at":"2026-12-20T15:00:00.000000Z","timezone":"UTC","went_live_at":null,"ended_at":null,"page_url":"https://media.example.test/live/r/lev-1","live_stream_id":"ls-1","replay_video_id":null,"embed_only":false,"ingest":%s}}}`
	for _, tc := range []struct{ source, ingest string }{
		{"encoder", `{"server_url":"rtmps://ingest.example.test/live","stream_key":"sk-1"}`},
		{"studio", `null`},
	} {
		body := fmt.Sprintf(event, tc.source, tc.ingest)
		client := testClient(func(*http.Request) (*http.Response, error) { return answer(201, nil, body), nil })
		created, err := client.LiveEvents.Create(context.Background(), LiveEventsCreateParams{Source: BroadcastSource(tc.source), Title: "Launch", ScheduledStartAt: "2026-12-20T15:00:00Z"})
		if err != nil {
			t.Fatal(err)
		}
		if created.ID != "lev-1" || created.Title != "Launch" {
			t.Errorf("%s: the event was read as %+v", tc.source, created)
		}
		switch {
		case tc.ingest == "null" && created.Ingest != nil:
			t.Errorf("%s: a null ingest must stay nil, got %+v", tc.source, created.Ingest)
		case tc.ingest != "null" && (created.Ingest == nil || created.Ingest.StreamKey != "sk-1"):
			t.Errorf("%s: the ingest details were read as %+v", tc.source, created.Ingest)
		}
	}
}

func TestALinkCarriesTheChoiceToAllowDownload(t *testing.T) {
	const link = `{"id":"link-1","type":"links","attributes":{"team_id":"7","allows_download":true,"status":"active","created_at":"2026-12-28T10:00:00.000000Z","url":"https://media.example.test/w/1"}}`
	var sent []string
	client := testClient(func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodGet {
			return answer(200, nil, `{"data":[`+link+`]}`), nil
		}
		body, err := io.ReadAll(r.Body)
		sent = append(sent, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/api/v1")+" "+string(body))
		return answer(200, nil, `{"data":`+link+`}`), err
	})
	ctx := context.Background()

	watch, err := client.Videos.CreateWatchLink(ctx, "vid-1", VideosCreateWatchLinkParams{Expiry: "7d", AllowsDownload: Ptr(true)})
	if err != nil || !watch.AllowsDownload {
		t.Errorf("the created Watch Link was read as %+v, %v", watch, err)
	}
	share, err := client.Folders.CreateShareLink(ctx, "fol-1", FoldersCreateShareLinkParams{Expiry: "7d", AllowsDownload: Ptr(true)})
	if err != nil || !share.AllowsDownload {
		t.Errorf("the created Folder Share Link was read as %+v, %v", share, err)
	}
	_, err = client.Videos.CreateWatchLink(ctx, "vid-1", VideosCreateWatchLinkParams{Expiry: "7d"})
	if err != nil {
		t.Error(err)
	}
	_, err = client.Folders.CreateShareLink(ctx, "fol-1", FoldersCreateShareLinkParams{Expiry: "7d"})
	if err != nil {
		t.Error(err)
	}
	changedWatch, err := client.Videos.UpdateWatchLink(ctx, "link-1", VideosUpdateWatchLinkParams{AllowsDownload: true})
	if err != nil || !changedWatch.AllowsDownload {
		t.Errorf("the changed Watch Link was read as %+v, %v", changedWatch, err)
	}
	changedShare, err := client.Folders.UpdateShareLink(ctx, "link-1", FoldersUpdateShareLinkParams{AllowsDownload: false})
	if err != nil || changedShare.ID != "link-1" {
		t.Errorf("the changed Folder Share Link was read as %+v, %v", changedShare, err)
	}
	want := []string{
		`POST /videos/vid-1/watch-links {"allows_download":true,"expiry":"7d"}`,
		`POST /folders/fol-1/share-links {"allows_download":true,"expiry":"7d"}`,
		`POST /videos/vid-1/watch-links {"expiry":"7d"}`,
		`POST /folders/fol-1/share-links {"expiry":"7d"}`,
		`PATCH /watch-links/link-1 {"allows_download":true}`,
		`PATCH /folder-share-links/link-1 {"allows_download":false}`,
	}
	if got := strings.Join(sent, "\n"); got != strings.Join(want, "\n") {
		t.Errorf("sent\n%s\nwant\n%s", got, strings.Join(want, "\n"))
	}

	watchLinks, err := client.Videos.WatchLinks(ctx, "vid-1")
	if err != nil || len(watchLinks) != 1 || !watchLinks[0].AllowsDownload {
		t.Errorf("the listed Watch Links were read as %+v, %v", watchLinks, err)
	}
	shareLinks, err := client.Folders.ShareLinks(ctx, "fol-1")
	if err != nil || len(shareLinks) != 1 || !shareLinks[0].AllowsDownload {
		t.Errorf("the listed Folder Share Links were read as %+v, %v", shareLinks, err)
	}
}

func TestAListedVideoReadsItsSearchMarkup(t *testing.T) {
	body := []byte(`{"id":"vid-1","type":"videos","attributes":{"team_id":"1","created_by":null,"title":"Intro","tags":[],
		"custom_fields":{},"not_matching_fields":[],"status":"ready","origin":"uploaded","search_listing":true,
		"search_markup":{"video_object":{"@context":"https://schema.org","@type":"VideoObject","name":"Intro",
		"thumbnailUrl":"https://cdn.example.test/poster.jpg","uploadDate":"2026-01-01T00:00:00Z","embedUrl":"https://example.test/embed/vid-1",
		"contentUrl":"https://example.test/search/vid-1.m3u8"},"key_moments":[{"name":"Start","start_offset":0,"end_offset":30}]},
		"created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-01T00:00:00Z"},"meta":{"available_actions":[]}}`)

	var got Video
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	markup := got.SearchMarkup
	if !got.SearchListing || markup == nil {
		t.Fatalf("a listed Video was read as listing %v with the markup %+v", got.SearchListing, markup)
	}
	object := markup.VideoObject
	if object.Context != "https://schema.org" || object.Type != "VideoObject" || object.ContentURL != "https://example.test/search/vid-1.m3u8" || object.Description != nil {
		t.Errorf("the VideoObject was read as %+v", object)
	}
	if len(markup.KeyMoments) != 1 || markup.KeyMoments[0] != (VideoSearchMarkupKeyMoment{Name: "Start", StartOffset: 0, EndOffset: 30}) {
		t.Errorf("the key moments were read as %+v", markup.KeyMoments)
	}
}

func TestVideoReadsMissingFieldsAsZeroValues(t *testing.T) {
	client := testClient(func(*http.Request) (*http.Response, error) {
		return answer(200, nil, `{"data":{"id":"vid-1","attributes":{"title":"Intro"}}}`), nil
	})
	video, err := client.Videos.Get(context.Background(), "vid-1", VideosGetParams{})
	if err != nil {
		t.Fatal(err)
	}
	if video.Title != "Intro" || video.SearchListing || video.Status != "" {
		t.Errorf("got title %q, search listing %v and status %q", video.Title, video.SearchListing, video.Status)
	}
}

func TestUpdateReturnsTheVideoWithNullFields(t *testing.T) {
	client := testClient(func(*http.Request) (*http.Response, error) {
		return answer(200, nil, `{"data":{"id":"vid-1","attributes":{"title":"New title","status":null},"meta":{}}}`), nil
	})
	video, err := client.Videos.Update(context.Background(), "vid-1", VideosUpdateParams{Title: "New title"})
	if err != nil {
		t.Fatal(err)
	}
	if video.ID != "vid-1" || video.Title != "New title" || video.Status != "" || video.SearchListing {
		t.Errorf("unexpected Video after update: %+v", video)
	}
}

func TestExportManifestWithoutSkippedHasNoSkippedVideos(t *testing.T) {
	client := testClient(func(*http.Request) (*http.Response, error) {
		return answer(200, nil, `{"data":{"id":"export-1","attributes":{"export":{},"counts":{},"videos":[],"objects":[]}}}`), nil
	})
	manifest, err := client.Exports.ManifestForVideo(context.Background(), "vid-1", ExportsManifestForVideoParams{})
	if err != nil {
		t.Fatal(err)
	}
	if manifest.ID != "export-1" || len(manifest.Skipped) != 0 {
		t.Errorf("got manifest %q with %d skipped Videos", manifest.ID, len(manifest.Skipped))
	}
}

func TestVideoNeedsDataAndID(t *testing.T) {
	for field, body := range map[string]string{"data": `{}`, "id": `{"data":{"attributes":{}}}`} {
		client := testClient(func(*http.Request) (*http.Response, error) {
			return answer(200, nil, body), nil
		})
		_, err := client.Videos.Get(context.Background(), "vid-1", VideosGetParams{})
		var missing *Error
		if !errors.Is(err, ErrMissingField) || !errors.As(err, &missing) || missing.Field != field || missing.Retryable {
			t.Errorf("without %s, got %v", field, err)
		}
	}
}

func TestAResourceReadsItsOwnMeta(t *testing.T) {
	video := func(meta string) []byte {
		return []byte(`{"id":"vid-1","type":"videos","attributes":{"team_id":"1","created_by":{"type":"api_key","id":"4"},"title":"Intro","tags":[],
			"custom_fields":{},"not_matching_fields":[],"status":"ready","origin":"live","search_listing":false,"search_markup":null,"created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-01T00:00:00Z"}` + meta + `}`)
	}
	folder := func(meta string) []byte {
		return []byte(`{"id":"f-1","type":"folders","attributes":{"team_id":"1","created_by":null,"name":"Webinars","parent_id":null,"created_at":"2025-01-01T00:00:00Z","updated_at":"2025-01-01T00:00:00Z"}` + meta + `}`)
	}

	var got Video
	if err := json.Unmarshal(video(`,"meta":{"available_actions":["show_video","archive_video"]}`), &got); err != nil {
		t.Fatal(err)
	}
	if got.Meta == nil || strings.Join(got.Meta.AvailableActions, ",") != "show_video,archive_video" {
		t.Errorf("a Video's actions were read as %+v", got.Meta)
	}

	var listed, written Folder
	if err := json.Unmarshal(folder(`,"meta":{"videos_count":12}`), &listed); err != nil {
		t.Fatal(err)
	}
	if listed.Meta == nil || listed.Meta.VideosCount != 12 {
		t.Errorf("a listed Folder's count was read as %+v", listed.Meta)
	}
	// A Folder from a write or an include carries none.
	if err := json.Unmarshal(folder(``), &written); err != nil {
		t.Fatal(err)
	}
	if written.Meta != nil {
		t.Errorf("a Folder without a meta was read with %+v", written.Meta)
	}
}

// A struct that is printed or logged must not show a credential, whichever
// way the field is held: in a resource, in a part of one, in a list or in
// what a call sends.
func TestPrintingAValueHidesItsCredentials(t *testing.T) {
	account := TestAccount{ID: "acc-1", Token: "lv_secret-token", ExpiresAt: "2026-01-01T00:00:00Z", ClaimURL: "https://example.test/claim/secret-claim",
		MCPURL: "https://example.test/mcp", ClaudeMCPAdd: "claude mcp add lakeview --header 'Authorization: Bearer lv_secret-token'"}
	event := LiveEvent{Ingest: &LiveEventIngest{ServerURL: "rtmp://example.test/live", StreamKey: "secret-key"}}
	playback := Playback{Captions: []PlaybackCaption{{Language: "en", URL: "https://example.test/en.vtt?token=secret-caption"}}}
	sent := LiveStreamsChangeRestreamDestinationParams{Label: Ptr("Main"), StreamKey: Ptr("secret-key")}
	capability := Capability{TestAccount: &CapabilityTestAccount{ClaimURL: Ptr("https://example.test/claim/secret-claim")}}
	imported := ImportsCreateFromURLParams{URL: "https://example.test/clip.mp4?signature=secret-link"}
	meeting := LiveStreamsMeetingParams{MeetingURL: "https://example.test/j/1?pwd=secret-passcode"}
	booked := LiveEventsCreateParams{MeetingURL: Ptr("https://example.test/j/1?pwd=secret-passcode")}

	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, nil))
	var outputs []string
	for _, value := range []any{account, &account, []TestAccount{account}, event, &event, event.Ingest, *event.Ingest, playback, &playback, sent, &sent, capability, *capability.TestAccount, (*TestAccount)(nil), imported, &imported, meeting, &meeting, booked, &booked} {
		logger.Info("value", "value", value)
		outputs = append(outputs, fmt.Sprintf("%v %+v %#v %s %q", value, value, value, value, value), fmt.Sprint(value), fmt.Sprintln(value))
	}
	for _, output := range append(outputs, log.String()) {
		if strings.Contains(output, "secret") {
			t.Errorf("a credential is in the output: %s", output)
		}
	}
	// The rest of the value is still printed, and the field still holds the credential.
	if shown := fmt.Sprintf("%+v", account); !strings.Contains(shown, "Token:"+hiddenText) || !strings.Contains(shown, "MCPURL:https://example.test/mcp") {
		t.Errorf("the account prints as %s", shown)
	}
	if shown := fmt.Sprintf("%+v", TestAccount{}); strings.Contains(shown, hiddenText) {
		t.Errorf("an empty credential prints as hidden: %s", shown)
	}
	if account.Token != "lv_secret-token" || *sent.StreamKey != "secret-key" {
		t.Error("printing changed the value")
	}
	if written, err := json.Marshal(sent); err != nil || !strings.Contains(string(written), `"stream_key":"secret-key"`) {
		t.Errorf("the request body is %s (%v), want the real stream key", written, err)
	}
}

// The file's name says nothing to the SDK: without a content type nothing is
// sent, whatever the file ending.
func TestAnUploadWithoutAContentTypeIsRefusedBeforeSending(t *testing.T) {
	client := testClient(func(*http.Request) (*http.Response, error) {
		t.Error("a request was sent")
		return answer(500, nil, ""), nil
	})
	file := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(file, []byte("0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, start := client.Uploads.Start(context.Background(), file, "", UploadOptions{})
	_, track := client.AudioTracks.Upload(context.Background(), "vid-1", file, "", 142)
	for name, err := range map[string]error{"Start": start, "AudioTracks.Upload": track} {
		if !errors.Is(err, ErrInvalidArgument) || !strings.Contains(err.Error(), "content type") {
			t.Errorf("%s gave %v", name, err)
		}
	}
}

// A write is sent once, so a list it answers with comes back whole, as a
// slice, and never as a list that asks for more pages.
func TestAWriteThatAnswersWithAListReturnsItWhole(t *testing.T) {
	sent := 0
	client := testClient(func(r *http.Request) (*http.Response, error) {
		sent++
		return answer(202, nil, `{"data":[]}`), nil
	})
	var translations []CaptionTranslation
	translations, err := client.Videos.RequestCaptionTranslations(context.Background(), "vid-1", VideosRequestCaptionTranslationsParams{})
	if err != nil || len(translations) != 0 || sent != 1 {
		t.Errorf("got %v, %v after %d requests", translations, err, sent)
	}
}

func TestOnePageStillNeedsLastPageAndTotal(t *testing.T) {
	for field, meta := range map[string]string{"last_page": `{"total":0}`, "total": `{"last_page":1}`} {
		client := testClient(func(*http.Request) (*http.Response, error) {
			return answer(200, nil, `{"data":[],"meta":`+meta+`}`), nil
		})
		_, err := client.Videos.ListPage(context.Background(), VideosListParams{}, 1)
		var missing *Error
		if !errors.Is(err, ErrMissingField) || !errors.As(err, &missing) || missing.Field != field {
			t.Errorf("without %s, got %v", field, err)
		}
	}
}
