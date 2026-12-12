package lakeview

import (
	"context"
	"iter"
)

// TopLevel lists the Folders that are in no other Folder.
func (s *FoldersService) TopLevel(ctx context.Context) iter.Seq2[Folder, error] {
	return s.List(ctx, FoldersListParams{ParentID: Null[string]()})
}

// Inside lists the Folders directly inside the Folder parentID.
func (s *FoldersService) Inside(ctx context.Context, parentID string) iter.Seq2[Folder, error] {
	return s.List(ctx, FoldersListParams{ParentID: Value(parentID)})
}

// RevokeHLSLink revokes an HLS Link of a Screening. An HLS Link is revoked
// the same way as a Watch Link.
func (s *ScreeningsService) RevokeHLSLink(ctx context.Context, hlsLinkID string) error {
	return s.c.Videos.RevokeWatchLink(ctx, hlsLinkID)
}

// The related records a Video or a Folder can send along: pass them as the
// Include of Videos.Get and Folders.Get.
const (
	IncludeRenditions          = "renditions"
	IncludeAssets              = "assets"
	IncludeAudioTracks         = "audio_tracks"
	IncludeFolder              = "folder"
	IncludeLatestProcessingJob = "latest_processing_job"
	IncludeSubfolders          = "subfolders"
	IncludeVideos              = "videos"
)

// includedOf returns the included records of one kind, in the order sent.
func includedOf[T any](included []Included, pick func(Included) *T) []T {
	var out []T
	for _, record := range included {
		if found := pick(record); found != nil {
			out = append(out, *found)
		}
	}
	return out
}

// Renditions returns the Video's Renditions, when the call asked to include them.
func (d *VideoDocument) Renditions() []Rendition {
	return includedOf(d.Included, func(i Included) *Rendition { return i.Rendition })
}

// Assets returns the Video's Assets, when the call asked to include them.
func (d *VideoDocument) Assets() []Asset {
	return includedOf(d.Included, func(i Included) *Asset { return i.Asset })
}

// AudioTracks returns the Video's Audio Tracks, when the call asked to include them.
func (d *VideoDocument) AudioTracks() []AudioTrack {
	return includedOf(d.Included, func(i Included) *AudioTrack { return i.AudioTrack })
}

// IncludedFolder returns the Folder the Video is in, when the call asked to
// include it and the Video is in one.
func (d *VideoDocument) IncludedFolder() *Folder {
	for _, record := range d.Included {
		if record.Folder != nil {
			return record.Folder
		}
	}
	return nil
}

// LatestProcessingJob returns the Video's newest Processing Job, when the
// call asked to include it and the Video has one.
func (d *VideoDocument) LatestProcessingJob() *ProcessingJob {
	for _, record := range d.Included {
		if record.ProcessingJob != nil {
			return record.ProcessingJob
		}
	}
	return nil
}

// Subfolders returns the Folders directly inside this one, when the call
// asked to include them. The Folder's parent can be among the included
// records too, so only the Folders its relationships name are returned.
func (d *FoldersGetResult) Subfolders() []Folder {
	named := map[string]bool{}
	if d.Relationships != nil && d.Relationships.Subfolders != nil {
		for _, subfolder := range d.Relationships.Subfolders.Data {
			named[subfolder.ID] = true
		}
	}
	return includedOf(d.Included, func(i Included) *Folder {
		if i.Folder != nil && named[i.Folder.ID] {
			return i.Folder
		}
		return nil
	})
}

// Videos returns the Videos directly in this Folder, when the call asked to
// include them.
func (d *FoldersGetResult) Videos() []Video {
	return includedOf(d.Included, func(i Included) *Video { return i.Video })
}
