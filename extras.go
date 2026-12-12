package lakeview

import (
	"context"
	"iter"
)

// TopLevel lists the Folders that are in no other Folder.
func (s *FoldersService) TopLevel(ctx context.Context) iter.Seq2[Folder, error] {
	return s.List(ctx, FoldersListParams{ParentID: Ptr("null")})
}

// Inside lists the Folders directly inside the Folder parentID.
func (s *FoldersService) Inside(ctx context.Context, parentID string) iter.Seq2[Folder, error] {
	return s.List(ctx, FoldersListParams{ParentID: &parentID})
}

// RevokeHlsLink revokes an HLS Link of a Screening. An HLS Link is revoked
// the same way as a Watch Link.
func (s *ScreeningsService) RevokeHlsLink(ctx context.Context, hlsLinkID string) error {
	return s.c.Videos.RevokeWatchLink(ctx, hlsLinkID)
}
