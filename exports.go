package lakeview

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// ExportObject is one file of an export manifest: where it belongs and a
// presigned URL to fetch it from.
type ExportObject struct {
	VideoID  string  `json:"video_id"`
	Kind     string  `json:"kind"`
	Type     *string `json:"type"`
	Language *string `json:"language"`
	// Key is the file's path inside the export, with / between its parts.
	Key string `json:"key"`
	// URL is a presigned storage URL. It expires, and it is a credential.
	URL string `json:"url"`
}

// UnmarshalJSON checks that the fields the API always sends are there. The
// key may be empty here: an empty key is refused as unsafe when it is downloaded.
func (o *ExportObject) UnmarshalJSON(b []byte) error {
	type plain ExportObject
	return decodeObject(b, (*plain)(o), nil, "video_id", "kind", "url")
}

// ExportProgress is what an export download reports after each file.
type ExportProgress struct {
	ObjectsCompleted int
	TotalObjects     int
	BytesDownloaded  int64
}

// ExportOptions are the optional settings of Exports.Video and Exports.Library.
type ExportOptions struct {
	// Tiers adds more than the source files, such as [ExportTierRenditions].
	Tiers []ExportTier
	// OnProgress is called after each file. Return false to stop the download.
	OnProgress func(ExportProgress) bool
	// MaxPolls is how many times Library asks whether the Export is ready.
	// Zero means [DefaultMaxPolls]; a negative number is refused.
	MaxPolls int
}

// ExportResult is the outcome of Exports.Video and Exports.Library.
type ExportResult struct {
	// DownloadedKeys are the keys of the files written, in order.
	DownloadedKeys []string
	// Paused is true when OnProgress stopped the download early.
	Paused bool
}

// UnsafeExportKeyError means an export manifest has a key that would write
// outside the destination folder. Every key is checked before the first
// download, so nothing at all is fetched from such a manifest.
type UnsafeExportKeyError struct {
	Key    string
	Reason string
}

func (e *UnsafeExportKeyError) Error() string {
	return fmt.Sprintf("lakeview: unsafe export key %q: %s", e.Key, e.Reason)
}

// Is reports whether target is [ErrUnsafeExportKey].
func (e *UnsafeExportKeyError) Is(target error) bool { return target == ErrUnsafeExportKey }

// ExportManifestMissingError means an Export succeeded without a manifest.
type ExportManifestMissingError struct {
	ExportID string
}

func (e *ExportManifestMissingError) Error() string {
	return "lakeview: export " + e.ExportID + " succeeded without a manifest"
}

// Is reports whether target is [ErrExportManifestMissing].
func (e *ExportManifestMissingError) Is(target error) bool { return target == ErrExportManifestMissing }

// ExportObjectMissingError means a file's URL expired and the manifest read
// again to renew it no longer lists the file.
type ExportObjectMissingError struct {
	Key string
}

func (e *ExportObjectMissingError) Error() string {
	return fmt.Sprintf("lakeview: export object %q is no longer in the manifest", e.Key)
}

// Is reports whether target is [ErrExportObjectMissing].
func (e *ExportObjectMissingError) Is(target error) bool { return target == ErrExportObjectMissing }

// Video downloads every file of one Video's export into destinationDir.
func (s *ExportsService) Video(ctx context.Context, videoID, destinationDir string, options ExportOptions) (*ExportResult, error) {
	ctx = traced(ctx)
	fetch := func() (*ExportManifest, error) {
		return s.ManifestForVideo(ctx, videoID, ExportsManifestForVideoParams{Tiers: options.Tiers})
	}
	manifest, err := fetch()
	if err != nil {
		return nil, err
	}
	return s.c.downloadExport(ctx, manifest, destinationDir, fetch, options.OnProgress)
}

// Library asks Lakeview for an export of the whole library, waits until it
// is ready and downloads every file into destinationDir.
func (s *ExportsService) Library(ctx context.Context, destinationDir string, options ExportOptions) (*ExportResult, error) {
	ctx = traced(ctx)
	if options.MaxPolls < 0 {
		return nil, &InvalidArgumentError{Reason: fmt.Sprintf("ExportOptions.MaxPolls is %d: it must be at least 1, or 0 for the default", options.MaxPolls)}
	}
	created, err := s.Create(ctx, ExportsCreateParams{Tiers: options.Tiers})
	if err != nil {
		return nil, err
	}
	var waitOptions []WaitOption
	if options.MaxPolls != 0 {
		waitOptions = append(waitOptions, WithMaxPolls(options.MaxPolls))
	}
	wait := func() (*ExportManifest, error) {
		var latest *ExportOperationDocument
		err := s.c.pollUntilSucceeded(ctx, created.ID, waitOptions, func() (polled, error) {
			document, err := s.Get(ctx, created.ID)
			if err != nil {
				return polled{}, err
			}
			latest = document
			p := polled{id: document.ID, kind: document.Type, status: document.Status, documentWait: document.Meta.PollAfterSeconds}
			if document.Error != nil {
				p.errorClass, p.errorReason = text(document.Error.Class), text(document.Error.Reason)
			}
			return p, nil
		})
		if err != nil {
			return nil, err
		}
		if latest.Meta.Manifest == nil {
			return nil, &ExportManifestMissingError{ExportID: created.ID}
		}
		return latest.Meta.Manifest, nil
	}
	manifest, err := wait()
	if err != nil {
		return nil, err
	}
	return s.c.downloadExport(ctx, manifest, destinationDir, wait, options.OnProgress)
}

// maxManifestRefetches is how often one file's expired URL is renewed by
// reading the manifest again before the download gives up.
const maxManifestRefetches = 2

func (c *Client) downloadExport(ctx context.Context, manifest *ExportManifest, destinationDir string, refetch func() (*ExportManifest, error), onProgress func(ExportProgress) bool) (*ExportResult, error) {
	if err := os.MkdirAll(destinationDir, 0o755); err != nil {
		return nil, err
	}
	// Absolute first: resolved folders are compared with base as text, and a
	// relative base such as "." would match none of them.
	absolute, err := filepath.Abs(destinationDir)
	if err != nil {
		return nil, err
	}
	base, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, err
	}
	// The whole manifest is checked first: one unsafe key says the manifest
	// cannot be trusted, and then none of it is fetched.
	destinations := make([]string, len(manifest.Objects))
	for i, object := range manifest.Objects {
		if destinations[i], err = localPath(base, object.Key); err != nil {
			return nil, err
		}
	}
	urls := urlsByKey(manifest)
	result := &ExportResult{DownloadedKeys: []string{}}
	progress := ExportProgress{TotalObjects: len(manifest.Objects)}
	for i, object := range manifest.Objects {
		destination := destinations[i]
		for refetches := 0; ; refetches++ {
			address, listed := urls[object.Key]
			if !listed {
				return nil, &ExportObjectMissingError{Key: object.Key}
			}
			var written int64
			err := c.retryingStorage(ctx, func() (err error) {
				written, err = c.download(ctx, address, destination)
				return err
			})
			if err == nil {
				progress.BytesDownloaded += written
				break
			}
			// A 403 from storage means the presigned URLs have expired.
			var failure *StorageError
			if !errors.As(err, &failure) || failure.Status != http.StatusForbidden || refetches >= maxManifestRefetches {
				return nil, err
			}
			fresh, err := refetch()
			if err != nil {
				return nil, err
			}
			urls = urlsByKey(fresh)
		}
		result.DownloadedKeys = append(result.DownloadedKeys, object.Key)
		progress.ObjectsCompleted++
		if onProgress != nil && !onProgress(progress) {
			result.Paused = true
			return result, nil
		}
	}
	return result, nil
}

func urlsByKey(manifest *ExportManifest) map[string]string {
	urls := make(map[string]string, len(manifest.Objects))
	for _, object := range manifest.Objects {
		urls[object.Key] = object.URL
	}
	return urls
}

// localPath returns where a manifest key is written under base, or an
// [UnsafeExportKeyError] when the key would land outside it. The manifest
// comes from the network, so a key is never trusted to stay inside.
func localPath(base, key string) (string, error) {
	unsafe := func(reason string) (string, error) {
		return "", &UnsafeExportKeyError{Key: key, Reason: reason}
	}
	switch {
	case key == "":
		return unsafe("the key is empty")
	case key[0] == '/' || key[0] == '\\':
		return unsafe("absolute paths are not allowed")
	case len(key) >= 2 && key[1] == ':' && (key[0]|0x20 >= 'a' && key[0]|0x20 <= 'z'):
		return unsafe("drive letters are not allowed")
	}
	for _, segment := range strings.Split(strings.ReplaceAll(key, `\`, "/"), "/") {
		if segment == ".." {
			return unsafe("a .. segment is not allowed")
		}
	}
	target := filepath.Join(base, filepath.FromSlash(key))

	// A folder inside the destination may be a symbolic link that points
	// elsewhere, so the nearest folder that exists is resolved and checked.
	ancestor := filepath.Dir(target)
	for {
		resolved, err := filepath.EvalSymlinks(ancestor)
		if err == nil {
			if resolved != base && !strings.HasPrefix(resolved, base+string(filepath.Separator)) {
				return unsafe("it resolves outside the destination folder")
			}
			break
		}
		if parent := filepath.Dir(ancestor); parent != ancestor {
			ancestor = parent
			continue
		}
		return unsafe("its folder cannot be resolved")
	}
	// The file itself may also be a link left by an earlier run.
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return unsafe("a symbolic link is in its place")
	}
	return target, nil
}
