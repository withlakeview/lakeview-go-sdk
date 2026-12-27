package lakeview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// UploadProgress is what an upload reports after each part.
type UploadProgress struct {
	BytesUploaded  int64
	TotalBytes     int64
	PartsCompleted int
	TotalParts     int
}

// UploadOptions are the optional settings of Uploads.Start and Uploads.Resume.
type UploadOptions struct {
	// ContentType is the file's media type. Empty means it is taken from the
	// file ending: mp4, webm, mov, qt, mkv or ts. Resume does not use it.
	ContentType VideoMimeType
	// SourceMetadata is what the caller knows about the file. Lakeview
	// measures the duration and the resolution when they are left out.
	SourceMetadata UploadsFinalizeParamsSourceMetadata
	// FolderID puts the new Video in a Folder. Empty means the top level.
	FolderID string
	// OnProgress is called after each part. Return false to pause the upload;
	// continue it later with Uploads.Resume.
	OnProgress func(UploadProgress) bool
}

// UploadResult is the outcome of Uploads.Start and Uploads.Resume. When an
// upload fails after its Upload Session exists, the result is returned beside
// the error with Session set, so Uploads.Resume can continue it.
type UploadResult struct {
	Session UploadSession
	// Video is the new Video, or nil when OnProgress paused the upload.
	Video *Video
}

var videoContentTypes = map[string]VideoMimeType{
	".mp4": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime", ".qt": "video/quicktime",
	".mkv": "video/x-matroska", ".ts": "video/mp2t",
}

var audioContentTypes = map[string]AudioTrackMimeType{".aac": "audio/aac", ".mp3": "audio/mpeg", ".wav": "audio/wav"}

// Start uploads a file as a new Video: it creates an Upload Session, sends
// the file to storage one part at a time and finalizes the session.
func (s *UploadsService) Start(ctx context.Context, filePath string, options UploadOptions) (*UploadResult, error) {
	if err := refuseOwnKey(ctx); err != nil {
		return nil, err
	}
	size, err := fileSize(filePath)
	if err != nil {
		return nil, err
	}
	contentType := options.ContentType
	if contentType == "" {
		ending := strings.ToLower(filepath.Ext(filePath))
		if contentType = videoContentTypes[ending]; contentType == "" {
			return nil, invalidArgument("no content type is known for the file ending %q; set UploadOptions.ContentType", ending)
		}
	}
	session, err := s.CreateSession(ctx, UploadsCreateSessionParams{FileName: filepath.Base(filePath), FileSize: size, ContentType: contentType})
	if err != nil {
		return nil, err
	}
	return s.finish(ctx, session, filePath, options)
}

// Resume continues an upload that was paused or interrupted, sending only the
// parts the server does not have yet. The file must be the one the session
// was started for.
func (s *UploadsService) Resume(ctx context.Context, uploadSessionID, filePath string, options UploadOptions) (*UploadResult, error) {
	if err := refuseOwnKey(ctx); err != nil {
		return nil, err
	}
	if _, err := fileSize(filePath); err != nil {
		return nil, err
	}
	session, err := s.ResumeSession(ctx, uploadSessionID)
	if err != nil {
		return nil, err
	}
	return s.finish(ctx, session, filePath, options)
}

func (s *UploadsService) finish(ctx context.Context, session *UploadSession, filePath string, options UploadOptions) (*UploadResult, error) {
	result := &UploadResult{Session: *session}
	parts, err := s.c.uploadParts(ctx, filePath, session, options.OnProgress)
	if err != nil || parts == nil {
		return result, err
	}
	params := UploadsFinalizeParams{SourceMetadata: &options.SourceMetadata}
	// The three measures are sent as null unless the caller knows them, which
	// tells Lakeview to measure the file itself.
	for _, measure := range []*Nullable[int64]{&params.SourceMetadata.DurationSeconds, &params.SourceMetadata.ResolutionWidth, &params.SourceMetadata.ResolutionHeight} {
		if measure.IsZero() {
			*measure = Null[int64]()
		}
	}
	if options.FolderID != "" {
		params.FolderID = Value(options.FolderID)
	}
	for _, part := range parts {
		params.Parts = append(params.Parts, UploadsFinalizeParamsPart(part))
	}
	video, err := s.Finalize(ctx, session.ID, params)
	if err != nil {
		return result, err
	}
	result.Video = &video.Video
	return result, nil
}

// Upload sends an audio file as a new Audio Track of a Video. The file ending
// must be aac, mp3 or wav, and durationSeconds is the track's length.
func (s *AudioTracksService) Upload(ctx context.Context, videoID, filePath string, durationSeconds int64) (*AudioTrack, error) {
	if err := refuseOwnKey(ctx); err != nil {
		return nil, err
	}
	size, err := fileSize(filePath)
	if err != nil {
		return nil, err
	}
	ending := strings.ToLower(filepath.Ext(filePath))
	contentType := audioContentTypes[ending]
	if contentType == "" {
		return nil, invalidArgument("cannot upload %q as an audio track: Lakeview accepts aac, mp3 and wav", ending)
	}
	session, err := s.CreateUpload(ctx, videoID, AudioTracksCreateUploadParams{FileName: filepath.Base(filePath), FileSize: size, ContentType: contentType})
	if err != nil {
		return nil, err
	}
	parts, err := s.c.uploadParts(ctx, filePath, session, nil)
	if err != nil {
		return nil, err
	}
	params := AudioTracksFinalizeUploadParams{DeclaredDurationSeconds: durationSeconds}
	for _, part := range parts {
		params.Parts = append(params.Parts, AudioTracksFinalizeUploadParamsPart(part))
	}
	return s.FinalizeUpload(ctx, videoID, session.ID, params)
}

func fileSize(filePath string) (int64, error) {
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return 0, invalidArgument("cannot upload %q: the file is missing, unreadable or empty", filePath)
	}
	return info.Size(), nil
}

type uploadedPart struct {
	PartNumber int64  `json:"part_number"`
	ETag       string `json:"etag"`
}

// uploadParts sends every part the server still misses, in the order the
// server lists them, and returns all parts in ascending order. It returns nil
// parts when onProgress paused the upload.
func (c *Client) uploadParts(ctx context.Context, filePath string, session *UploadSession, onProgress func(UploadProgress) bool) ([]uploadedPart, error) {
	size, err := fileSize(filePath)
	if err != nil {
		return nil, err
	}
	if size != session.FileSize {
		return nil, invalidArgument("%q is %d bytes, but its Upload Session was started for %d", filePath, size, session.FileSize)
	}
	file, err := os.Open(filePath)
	if err != nil {
		return nil, invalidArgument("cannot open %q: %v", filePath, err)
	}
	defer file.Close()

	partLength := func(number int64) int64 {
		return max(0, min(session.PartSize, size-(number-1)*session.PartSize))
	}
	progress := UploadProgress{TotalBytes: size, TotalParts: int(session.TotalParts)}
	parts := make([]uploadedPart, 0, len(session.CompletedParts)+len(session.PresignedURLs))
	for _, done := range session.CompletedParts {
		parts = append(parts, uploadedPart(done))
		progress.BytesUploaded += partLength(done.PartNumber)
		progress.PartsCompleted++
	}
	for _, part := range session.PresignedURLs {
		etag, err := c.putPart(ctx, part.URL, file, (part.PartNumber-1)*session.PartSize, partLength(part.PartNumber))
		if err != nil {
			return nil, err
		}
		parts = append(parts, uploadedPart{PartNumber: part.PartNumber, ETag: etag})
		progress.BytesUploaded += partLength(part.PartNumber)
		progress.PartsCompleted++
		if onProgress != nil && !onProgress(progress) {
			return nil, nil
		}
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].PartNumber < parts[j].PartNumber })
	return parts, nil
}

// putPart uploads length bytes of file from offset and returns the part's
// ETag exactly as storage sent it, quotes included: finalize needs it
// unchanged. It tries up to three times, waiting 100 ms and then 200 ms:
// no answer, a server error, a timeout or a rate limit can pass on a later
// try. The error never shows the URL's query string, which is a credential.
func (c *Client) putPart(ctx context.Context, address string, file io.ReaderAt, offset, length int64) (string, error) {
	shown := "(unreadable URL)"
	parsed, err := url.Parse(address)
	if err == nil {
		shown = parsed.Scheme + "://" + parsed.Host + parsed.EscapedPath()
	}
	failed := func(status int, reason string) *Error {
		return &Error{Kind: ErrStorage, Status: status, Detail: "PUT " + shown + ": " + reason}
	}
	var etag string
	for try := 1; ; try++ {
		failure := func() *Error {
			req, err := http.NewRequestWithContext(ctx, http.MethodPut, address, io.NewSectionReader(file, offset, length))
			if err != nil {
				return failed(0, "the URL cannot be used")
			}
			req.ContentLength = length
			req.Header.Set("Content-Type", "application/octet-stream")
			resp, err := c.storage.Do(req)
			if err != nil {
				// The HTTP client's own error repeats the full URL, so only its cause is kept.
				var wrapped *url.Error
				if errors.As(err, &wrapped) {
					err = wrapped.Err
				}
				cause := strings.ReplaceAll(err.Error(), address, shown)
				if parsed != nil && parsed.RawQuery != "" {
					cause = strings.ReplaceAll(cause, parsed.RawQuery, "")
				}
				return failed(0, "no answer: "+cause)
			}
			defer resp.Body.Close()
			_, _ = io.Copy(io.Discard, resp.Body)
			if resp.StatusCode < 200 || resp.StatusCode > 299 {
				return failed(resp.StatusCode, fmt.Sprintf("HTTP %d", resp.StatusCode))
			}
			if resp.Header.Get("ETag") == "" {
				return failed(resp.StatusCode, "the answer has no ETag")
			}
			etag = resp.Header.Get("ETag")
			return nil
		}()
		switch {
		case failure == nil:
			return etag, nil
		case ctx.Err() != nil:
			return "", ctx.Err()
		}
		retryable := failure.Status == 0 || failure.Status >= 500 || failure.Status == http.StatusRequestTimeout || failure.Status == http.StatusTooManyRequests
		if !retryable || try >= maxTries {
			return "", failure
		}
		if err := c.sleep(ctx, 100*time.Millisecond<<(try-1)); err != nil {
			return "", err
		}
	}
}
