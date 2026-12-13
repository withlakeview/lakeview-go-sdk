package lakeview

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// conformanceCase is one case of conformance/cases; conformance/README.md
// defines the format.
type conformanceCase struct {
	ID        string
	Kind      string
	Secrets   []string
	Body      string
	Signature *string
	Call      struct {
		Resource, Method string
		Args             map[string]any
	}
	Files     map[string]string
	Exchanges []exchange
	Expect    map[string]any
}

type exchange struct {
	Request struct {
		Method         string
		URL            string
		Query          map[string]string
		Headers        map[string]*string
		IdempotencyKey json.RawMessage `json:"idempotency_key"`
		JSON           json.RawMessage
		Text           *string
	}
	WaitBeforeMS int64 `json:"wait_before_ms"`
	Response     struct {
		Status       int
		Headers      map[string]string
		JSON         json.RawMessage
		Text         *string
		NetworkError bool `json:"network_error"`
	}
}

// scriptedHTTP plays a case's exchanges in place of the network and writes
// down every difference between what the SDK sent and what the case expects.
type scriptedHTTP struct {
	exchanges []exchange
	next      int
	slept     time.Duration
	keys      map[string]string
	problems  []string
}

func (s *scriptedHTTP) problem(format string, args ...any) {
	s.problems = append(s.problems, fmt.Sprintf(format, args...))
}

func (s *scriptedHTTP) sleep(_ context.Context, d time.Duration) error {
	s.slept += d
	return nil
}

func (s *scriptedHTTP) RoundTrip(req *http.Request) (*http.Response, error) {
	if s.next >= len(s.exchanges) {
		s.problem("request %d (%s %s) comes after the last exchange", s.next+1, req.Method, req.URL.Path)
		return nil, errors.New("no exchange left")
	}
	n := s.next + 1
	x := s.exchanges[s.next]
	s.next++

	slept := s.slept.Milliseconds()
	s.slept = 0
	if slept < x.WaitBeforeMS || slept > x.WaitBeforeMS+1000 || (x.WaitBeforeMS == 0 && slept != 0) {
		s.problem("request %d: slept %d ms before it, want %d", n, slept, x.WaitBeforeMS)
	}
	if req.Method != x.Request.Method {
		s.problem("request %d: method %s, want %s", n, req.Method, x.Request.Method)
	}
	bare := *req.URL
	bare.RawQuery = ""
	if bare.String() != x.Request.URL {
		s.problem("request %d: URL %s, want %s", n, bare.String(), x.Request.URL)
	}
	query := map[string]string{}
	for name, values := range req.URL.Query() {
		query[name] = strings.Join(values, ",")
	}
	if x.Request.Query == nil {
		x.Request.Query = map[string]string{}
	}
	if !reflect.DeepEqual(query, x.Request.Query) {
		s.problem("request %d: query %v, want %v", n, query, x.Request.Query)
	}
	for name, want := range x.Request.Headers {
		got, sent := req.Header[http.CanonicalHeaderKey(name)]
		switch {
		case want == nil && sent:
			s.problem("request %d: header %s must be absent", n, name)
		case want != nil && (!sent || got[0] != *want):
			s.problem("request %d: header %s is %q, want %q", n, name, got, *want)
		}
	}
	if raw := x.Request.IdempotencyKey; len(raw) > 0 {
		key := req.Header.Get("Idempotency-Key")
		var label *string
		_ = json.Unmarshal(raw, &label)
		switch {
		case label == nil && key != "":
			s.problem("request %d: carries an idempotency key", n)
		case label != nil && key == "":
			s.problem("request %d: carries no idempotency key", n)
		case label != nil:
			for other, value := range s.keys {
				if (other == *label) != (value == key) {
					s.problem("request %d: idempotency key for %q clashes with %q", n, *label, other)
				}
			}
			s.keys[*label] = key
		}
	}
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
	}
	if x.Request.JSON != nil && !sameJSON(body, x.Request.JSON) {
		s.problem("request %d: body %s, want %s", n, body, x.Request.JSON)
	}
	if x.Request.Text != nil && string(body) != *x.Request.Text {
		s.problem("request %d: body %q, want %q", n, body, *x.Request.Text)
	}

	if x.Response.NetworkError {
		return nil, errors.New("connection refused")
	}
	answer := []byte(x.Response.JSON)
	if x.Response.Text != nil {
		answer = []byte(*x.Response.Text)
	}
	header := http.Header{}
	for name, value := range x.Response.Headers {
		header.Set(name, value)
	}
	return &http.Response{StatusCode: x.Response.Status, Header: header, Body: io.NopCloser(bytes.NewReader(answer)), ContentLength: int64(len(answer)), Request: req}, nil
}

func sameJSON(a, b []byte) bool {
	var left, right any
	return json.Unmarshal(a, &left) == nil && json.Unmarshal(b, &right) == nil && reflect.DeepEqual(left, right)
}

// plain turns a value into what encoding/json would read it back as, so a
// result compares with a case's JSON whatever Go types it uses.
func plain(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

func loadCases(t *testing.T) []conformanceCase {
	t.Helper()
	files, err := filepath.Glob("conformance/cases/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no conformance cases found: %v", err)
	}
	var all []conformanceCase
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var cases []conformanceCase
		if err := json.Unmarshal(raw, &cases); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		all = append(all, cases...)
	}
	return all
}

func TestConformance(t *testing.T) {
	cases := loadCases(t)
	// The hub has 194 cases; a lower number means some were not found.
	if len(cases) < 194 {
		t.Fatalf("found %d cases, want at least 194", len(cases))
	}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			switch c.Kind {
			case "webhook":
				signature := ""
				if c.Signature != nil {
					signature = *c.Signature
				}
				if got := VerifyWebhookSignature(c.Secrets, []byte(c.Body), signature); got != c.Expect["valid"] {
					t.Errorf("valid = %v, want %v", got, c.Expect["valid"])
				}
			case "call":
				runCallCase(t, c)
			default:
				t.Fatalf("unknown kind %q", c.Kind)
			}
		})
	}
}

func runCallCase(t *testing.T, c conformanceCase) {
	root := t.TempDir()
	in, out := filepath.Join(root, "in"), filepath.Join(root, "out")
	for _, dir := range []string{in, out} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range c.Files {
		if err := os.WriteFile(filepath.Join(in, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	script := &scriptedHTTP{exchanges: c.Exchanges, keys: map[string]string{}}
	client := New("test-token",
		WithBaseURL("https://api.example.test/api/v1"),
		WithHTTPClient(&http.Client{Transport: script}),
		WithStorageHTTPClient(&http.Client{Transport: script}))
	client.sleep = script.sleep

	progress := []any{}
	result, err := makeCall(client, c, in, out, &progress)

	if script.next < len(script.exchanges) {
		script.problem("%d exchanges were never used", len(script.exchanges)-script.next)
	}
	if script.slept != 0 {
		script.problem("slept %v after the last exchange", script.slept)
	}
	for _, problem := range script.problems {
		t.Error(problem)
	}

	if want, failed := c.Expect["error"].(map[string]any); failed {
		if err == nil {
			t.Fatalf("the call returned %v, want an error %v", result, want)
		}
		got := plain(errorKeys(err)).(map[string]any)
		for key, value := range want {
			if !reflect.DeepEqual(got[key], value) {
				t.Errorf("error %s = %#v, want %#v (error: %v)", key, got[key], value, err)
			}
		}
	} else {
		if err != nil {
			t.Fatalf("the call failed: %v", err)
		}
		if got := plain(result); !reflect.DeepEqual(got, c.Expect["result"]) {
			t.Errorf("result = %v, want %v", got, c.Expect["result"])
		}
	}
	if want, ok := c.Expect["progress"]; ok && !reflect.DeepEqual(plain(progress), want) {
		t.Errorf("progress = %v, want %v", plain(progress), want)
	}
	if want, ok := c.Expect["files"]; ok {
		got := map[string]any{}
		_ = filepath.WalkDir(out, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() {
				content, _ := os.ReadFile(path)
				relative, _ := filepath.Rel(out, path)
				got[filepath.ToSlash(relative)] = string(content)
			}
			return nil
		})
		if !reflect.DeepEqual(got, want) {
			t.Errorf("files = %v, want %v", got, want)
		}
	}
	// Anything beside in/ and out/ was written outside the destination.
	entries, _ := os.ReadDir(root)
	if len(entries) != 2 {
		t.Errorf("the case folder holds %d entries, want only in/ and out/", len(entries))
	}
}

// makeCall makes the one SDK call a case names and returns what the case
// compares its result with.
func makeCall(client *Client, c conformanceCase, in, out string, progress *[]any) (any, error) {
	ctx := context.Background()
	text := func(name string) string { s, _ := c.Call.Args[name].(string); return s }
	number := func(name string) int { f, _ := c.Call.Args[name].(float64); return int(f) }
	pauseAfter := number("pause_after")
	keepGoing := func(event any) bool {
		*progress = append(*progress, event)
		return len(*progress) != pauseAfter
	}
	ids := func(list any, err error) (any, error) {
		if err != nil {
			return nil, err
		}
		return map[string]any{"ids": list}, nil
	}
	var waitOptions []WaitOption
	if number("max_polls") > 0 {
		waitOptions = append(waitOptions, WithMaxPolls(number("max_polls")))
	}
	uploadOptions := UploadOptions{
		ContentType: text("content_type"),
		OnProgress: func(p UploadProgress) bool {
			return keepGoing(map[string]any{"bytes_uploaded": p.BytesUploaded, "total_bytes": p.TotalBytes, "parts_completed": p.PartsCompleted, "total_parts": p.TotalParts})
		},
	}
	uploadOptions.SourceMetadata, _ = c.Call.Args["source_metadata"].(map[string]any)
	if folder := number("folder_id"); folder != 0 {
		uploadOptions.FolderID = strconv.Itoa(folder)
	}
	uploaded := func(result *UploadResult, err error) (any, error) {
		if err != nil {
			return nil, err
		}
		outcome := map[string]any{"complete": result.Video != nil, "session_id": result.Session.ID, "video_id": nil}
		if result.Video != nil {
			outcome["video_id"] = result.Video.ID
		}
		return outcome, nil
	}
	exportOptions := ExportOptions{
		MaxPolls: number("max_polls"),
		OnProgress: func(p ExportProgress) bool {
			return keepGoing(map[string]any{"objects_completed": p.ObjectsCompleted, "total_objects": p.TotalObjects, "bytes_downloaded": p.BytesDownloaded})
		},
	}
	tiers, _ := c.Call.Args["tiers"].([]any)
	for _, tier := range tiers {
		exportOptions.Tiers = append(exportOptions.Tiers, ExportTier(tier.(string)))
	}
	exported := func(result *ExportResult, err error) (any, error) {
		if err != nil {
			return nil, err
		}
		return map[string]any{"downloaded_keys": result.DownloadedKeys, "paused": result.Paused}, nil
	}

	switch c.Call.Resource + "." + c.Call.Method {
	case "videos.get":
		video, err := client.Videos.Get(ctx, text("video_id"), VideosGetParams{})
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": video.ID}, nil
	case "videos.delete":
		return nil, client.Videos.Delete(ctx, text("video_id"))
	case "videos.renditions":
		renditions, err := client.Videos.Renditions(ctx, text("video_id"))
		list := []string{}
		for _, rendition := range renditions {
			list = append(list, rendition.ID)
		}
		return ids(list, err)
	case "videos.list":
		list := []string{}
		for video, err := range client.Videos.List(ctx, VideosListParams{}) {
			if err != nil {
				return nil, err
			}
			list = append(list, video.ID)
		}
		return ids(list, nil)
	case "stats.dailyRows":
		list := []string{}
		for row, err := range client.Stats.DailyRows(ctx, StatsDailyRowsParams{}) {
			if err != nil {
				return nil, err
			}
			list = append(list, row.ID)
		}
		return ids(list, nil)
	case "operations.wait":
		operation, err := client.Operations.Wait(ctx, text("operation_id"), waitOptions...)
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": operation.ID, "status": operation.Status}, nil
	case "uploads.start":
		return uploaded(client.Uploads.Start(ctx, filepath.Join(in, text("file")), uploadOptions))
	case "uploads.resume":
		return uploaded(client.Uploads.Resume(ctx, text("upload_session_id"), filepath.Join(in, text("file")), uploadOptions))
	case "exports.video":
		return exported(client.Exports.Video(ctx, text("video_id"), out, exportOptions))
	case "exports.library":
		return exported(client.Exports.Library(ctx, out, exportOptions))
	case "liveEvents.list":
		list := []string{}
		for event, err := range client.LiveEvents.List(ctx, LiveEventsListParams{}) {
			if err != nil {
				return nil, err
			}
			list = append(list, event.ID)
		}
		return ids(list, nil)
	case "liveEvents.createRegistration":
		p := LiveEventsCreateRegistrationParams{FirstName: text("first_name"), LastName: text("last_name"), Email: text("email")}
		if notify, ok := c.Call.Args["notify"].(bool); ok {
			p.Notify = &notify
		}
		registration, err := client.LiveEvents.CreateRegistration(ctx, text("live_event_id"), p)
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": registration.ID, "join_url": registration.JoinURL}, nil
	}
	return nil, fmt.Errorf("the runner does not know the call %s.%s", c.Call.Resource, c.Call.Method)
}

// errorKeys lays an error out under the keys of the Errors section of
// conformance/README.md. An empty text is the error having no value for it.
func errorKeys(err error) map[string]any {
	orNil := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	var kind Kind
	if !errors.As(err, &kind) {
		kind = "not an error of this package: " + Kind(err.Error())
	}
	keys := map[string]any{}
	var (
		api        *APIError
		missing    *MissingFieldError
		paging     *ListPagingError
		failed     *OperationFailedError
		timedOut   *OperationTimedOutError
		unexpected *UnexpectedOperationStatusError
		storage    *StorageError
	)
	switch {
	case errors.As(err, &api):
		kind = api.Kind
		keys = map[string]any{"code": api.Code, "status": api.Status, "category": orNil(api.Category), "title": orNil(api.Title),
			"detail": orNil(api.Detail), "remediation": orNil(api.Remediation), "retryable": api.Retryable,
			"retry_after_seconds": api.RetryAfterSeconds, "docs_url": orNil(api.DocsURL)}
	case errors.As(err, &missing):
		kind = ErrMissingField
		keys = map[string]any{"field": missing.Field, "status": missing.Status, "retryable": false}
	case errors.As(err, &paging):
		kind = ErrListPaging
		keys = map[string]any{"retryable": paging.Retryable}
	case errors.As(err, &failed):
		kind = ErrOperationFailed
		keys = map[string]any{"operation_id": failed.OperationID, "operation_type": failed.OperationType, "status": failed.Status,
			"error_class": orNil(failed.ErrorClass), "error_reason": orNil(failed.ErrorReason)}
	case errors.As(err, &timedOut):
		kind = ErrOperationTimedOut
		keys = map[string]any{"operation_id": timedOut.OperationID, "last_status": timedOut.LastStatus, "max_polls": timedOut.MaxPolls}
	case errors.As(err, &unexpected):
		kind = ErrUnexpectedOperationStatus
		keys = map[string]any{"operation_id": unexpected.OperationID, "status": unexpected.Status}
	case errors.As(err, &storage):
		kind = ErrStorage
		keys = map[string]any{"status": nil}
		if storage.Status != 0 {
			keys["status"] = storage.Status
		}
	default:
		for _, known := range []Kind{ErrTransport, ErrUnsafeExportKey, ErrExportManifestMissing, ErrExportObjectMissing, ErrInvalidArgument} {
			if errors.Is(err, known) {
				kind = known
			}
		}
	}
	keys["kind"] = string(kind)
	return keys
}
