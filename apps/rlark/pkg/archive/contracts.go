package archive

import "github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"

type Scope = archiveapi.Scope
type Ref = archiveapi.Ref
type Snapshot = archiveapi.Snapshot
type Query = archiveapi.Query
type Page = archiveapi.Page
type Lookup = archiveapi.Lookup
type Tag = archiveapi.Tag
type Reader = archiveapi.Reader

var (
	ErrInvalid    = archiveapi.ErrInvalid
	ErrConflict   = archiveapi.ErrConflict
	ErrNotFound   = archiveapi.ErrNotFound
	ErrForbidden  = archiveapi.ErrForbidden
	ValidateRef   = archiveapi.ValidateRef
	ValidateQuery = archiveapi.ValidateQuery
)
