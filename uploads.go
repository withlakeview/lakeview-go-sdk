package lakeview

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
	ContentType string
	// SourceMetadata is what the caller knows about the file, such as
	// "duration_seconds". Lakeview measures what is left out.
	SourceMetadata map[string]any
	// FolderID puts the new Video in a Folder: a Folder's ID, as it is. Empty
	// means the top level of the library.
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

// check refuses options the finalize request could not carry, before the
// file is sent to storage and not after.
func (o UploadOptions) check() error {
	if o.FolderID == "" {
		return nil
	}
	_, err := numericID(o.FolderID).MarshalJSON()
	return err
}

var videoContentTypes = map[string]string{
	".mp4": "video/mp4", ".webm": "video/webm", ".mov": "video/quicktime", ".qt": "video/quicktime",
	".mkv": "video/x-matroska", ".ts": "video/mp2t",
}

var audioContentTypes = map[string]string{".aac": "audio/aac", ".mp3": "audio/mpeg", ".wav": "audio/wav"}

// Start uploads a file as a new Video: it creates an Upload Session, sends
// the file to storage one part at a time and finalizes the session.
func (s *UploadsService) Start(ctx context.Context, filePath string, options UploadOptions) (*UploadResult, error) {
	ctx = traced(ctx)
	if err := options.check(); err != nil {
		return nil, err
	}
	params, err := sessionParams(filePath, options.ContentType)
	if err != nil {
		return nil, err
	}
	plan, err := s.CreateSession(ctx, params)
	if err != nil {
		return nil, err
	}
	return s.runPlan(ctx, plan, filePath, options)
}

// Resume continues an upload that was paused or interrupted, sending only the
// parts the server does not have yet. The file must be the one the session
// was started for.
func (s *UploadsService) Resume(ctx context.Context, uploadSessionID, filePath string, options UploadOptions) (*UploadResult, error) {
	ctx = traced(ctx)
	if err := options.check(); err != nil {
		return nil, err
	}
	if _, err := fileSize(filePath); err != nil {
		return nil, err
	}
	plan, err := s.ResumeSession(ctx, uploadSessionID)
	if err != nil {
		return nil, err
	}
	return s.runPlan(ctx, plan, filePath, options)
}

// Preview tells whether a file fits the Team's quota and what uploading it
// would cost, without uploading anything. An empty contentType is taken from
// the file ending.
func (s *UploadsService) Preview(ctx context.Context, filePath, contentType string) (*OperationCost, error) {
	ctx = traced(ctx)
	params, err := sessionParams(filePath, contentType)
	if err != nil {
		return nil, err
	}
	return s.PreviewCreateSession(ctx, params)
}

func sessionParams(filePath, contentType string) (UploadsCreateSessionParams, error) {
	size, err := fileSize(filePath)
	if err != nil {
		return UploadsCreateSessionParams{}, err
	}
	if contentType == "" {
		ending := strings.ToLower(filepath.Ext(filePath))
		if contentType = videoContentTypes[ending]; contentType == "" {
			return UploadsCreateSessionParams{}, &InvalidArgumentError{Reason: fmt.Sprintf("no content type is known for the file ending %q; set UploadOptions.ContentType", ending)}
		}
	}
	return UploadsCreateSessionParams{FileName: filepath.Base(filePath), FileSize: size, ContentType: VideoMimeType(contentType)}, nil
}

func fileSize(filePath string) (int64, error) {
	info, err := os.Stat(filePath)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return 0, &InvalidArgumentError{Reason: fmt.Sprintf("cannot upload %q: the file is missing, unreadable or empty", filePath)}
	}
	return info.Size(), nil
}

type uploadedPart struct {
	PartNumber int64  `json:"part_number"`
	ETag       string `json:"etag"`
}

func (s *UploadsService) runPlan(ctx context.Context, plan *UploadSessionDocument, filePath string, options UploadOptions) (*UploadResult, error) {
	result := &UploadResult{Session: plan.UploadSession}
	parts, err := s.c.uploadParts(ctx, filePath, &plan.UploadSession, plan.Meta, options.OnProgress)
	if err != nil {
		return result, err
	}
	if parts == nil {
		return result, nil
	}

	// The three measures are sent as null unless the caller knows them, which
	// tells Lakeview to measure the file itself.
	metadata := map[string]any{"duration_seconds": nil, "resolution_width": nil, "resolution_height": nil}
	maps.Copy(metadata, options.SourceMetadata)
	payload := map[string]any{"parts": parts, "source_metadata": metadata}
	if options.FolderID != "" {
		payload["folder_id"] = numericID(options.FolderID)
	}
	if err := checkID("the Upload Session's id", plan.ID); err != nil {
		return result, err
	}
	body, err := encodeJSON(payload)
	if err != nil {
		// A Folder id that is no number says so itself; anything else that
		// cannot be written is in the caller's metadata.
		var refused *InvalidArgumentError
		if !errors.As(err, &refused) {
			err = &InvalidArgumentError{Reason: "UploadOptions.SourceMetadata cannot be written as JSON: " + err.Error()}
		}
		return result, err
	}
	var video VideoDocument
	r := &request{method: "POST", path: "/uploads/" + escape(plan.ID) + "/finalize", body: body, contentType: "application/json"}
	if err := s.c.call(ctx, r, &video); err != nil {
		return result, err
	}
	result.Video = &video.Video
	return result, nil
}

// uploadParts sends every part the server still misses, in the order the
// server lists them, and returns all parts in ascending order. It returns nil
// parts when onProgress paused the upload.
func (c *Client) uploadParts(ctx context.Context, filePath string, session *UploadSession, plan UploadPlan, onProgress func(UploadProgress) bool) ([]uploadedPart, error) {
	size, err := fileSize(filePath)
	if err != nil {
		return nil, err
	}
	if size != session.FileSize {
		return nil, &InvalidArgumentError{Reason: fmt.Sprintf("%q is %d bytes, but its Upload Session was started for %d", filePath, size, session.FileSize)}
	}
	file, err := os.Open(filePath)
	if err != nil {
		return nil, &InvalidArgumentError{Reason: fmt.Sprintf("cannot open %q: %v", filePath, err)}
	}
	defer file.Close()

	partLength := func(number int64) int64 {
		return max(0, min(session.PartSize, size-(number-1)*session.PartSize))
	}
	progress := UploadProgress{TotalBytes: size, TotalParts: int(session.TotalParts)}
	parts := make([]uploadedPart, 0, len(plan.CompletedParts)+len(plan.PresignedURLs))
	for _, done := range plan.CompletedParts {
		parts = append(parts, uploadedPart(done))
		progress.BytesUploaded += partLength(done.PartNumber)
		progress.PartsCompleted++
	}
	for _, part := range plan.PresignedURLs {
		var etag string
		err := c.retryingStorage(ctx, func() (err error) {
			etag, err = c.putPart(ctx, part.URL, file, (part.PartNumber-1)*session.PartSize, partLength(part.PartNumber))
			return err
		})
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

// Upload sends an audio file as a new Audio Track of a Video. The file ending
// must be aac, mp3 or wav, and durationSeconds is the track's length.
func (s *AudioTracksService) Upload(ctx context.Context, videoID, filePath string, durationSeconds int64) (*AudioTrack, error) {
	ctx = traced(ctx)
	size, err := fileSize(filePath)
	if err != nil {
		return nil, err
	}
	ending := strings.ToLower(filepath.Ext(filePath))
	contentType := audioContentTypes[ending]
	if contentType == "" {
		return nil, &InvalidArgumentError{Reason: fmt.Sprintf("cannot upload %q as an audio track: Lakeview accepts aac, mp3 and wav", ending)}
	}
	plan, err := s.CreateUpload(ctx, videoID, AudioTracksCreateUploadParams{FileName: filepath.Base(filePath), FileSize: size, ContentType: AudioTrackMimeType(contentType)})
	if err != nil {
		return nil, err
	}
	parts, err := s.c.uploadParts(ctx, filePath, &plan.UploadSession, plan.Meta, nil)
	if err != nil {
		return nil, err
	}
	params := AudioTracksFinalizeUploadParams{DeclaredDurationSeconds: durationSeconds}
	for _, part := range parts {
		params.Parts = append(params.Parts, AudioTracksFinalizeUploadParamsPart(part))
	}
	return s.FinalizeUpload(ctx, videoID, plan.ID, params)
}
