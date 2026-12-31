package server

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/pkg/archive"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/resourcequery"
)

func (s *Server) registerSnapshotRoutes(core *gin.RouterGroup) {
	for _, kind := range []string{"jobs", "workflows", "tasks", "nodes"} {
		group := core.Group("/snapshots/" + kind)
		group.GET("", s.snapshotList(kind))
		if kind == "jobs" || kind == "workflows" {
			s.registerNamedSnapshots(group, kind)
		}
	}
	for _, kind := range []string{"tasks", "nodes"} {
		group := core.Group("/snapshots/namespaces/:namespace/" + kind)
		group.GET("", s.snapshotList(kind))
		s.registerNamedSnapshots(group, kind)
	}
	core.GET("/snapshots/jobs/tag-values", s.snapshotTags)
	core.DELETE("/snapshots/jobs/resources/:name/latest", s.snapshotDeleteJob)
	core.POST("/snapshots/jobs/resources/:name/restore", s.snapshotRestore)
}
func (s *Server) registerNamedSnapshots(group *gin.RouterGroup, kind string) {
	group.GET("/resources/:name/latest", s.snapshotGet(kind, false))
	group.GET("/resources/:name/instances", s.snapshotInstances(kind))
	group.GET("/resources/:name/instances/:uid", s.snapshotGet(kind, true))
}
func (s *Server) snapshotQuery(c *gin.Context, kind string) (archive.Query, bool) {
	q, err := archiveapi.ParseQuery(c.Request.URL.Query(), kind, c.Param("namespace"))
	if err != nil {
		archiveError(c, err)
		return q, false
	}
	return q, true
}
func (s *Server) snapshotList(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !s.authorizeArchive(c) {
			return
		}
		q, ok := s.snapshotQuery(c, kind)
		if !ok {
			return
		}
		page, err := s.archiveStore.List(c.Request.Context(), q)
		if err != nil {
			archiveError(c, err)
			return
		}
		c.JSON(http.StatusOK, page)
	}
}
func (s *Server) snapshotInstances(kind string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !s.authorizeArchive(c) {
			return
		}
		q, ok := s.snapshotQuery(c, kind)
		if !ok {
			return
		}
		if view := c.Query("view"); view != "" && view != "instances" {
			archiveError(c, archive.ErrInvalid)
			return
		}
		q.View = "instances"
		q.Options.FieldSelector = append(q.Options.FieldSelector, resourcequery.FieldSelector{Path: "metadata.name", Op: "=", Value: c.Param("name")})
		page, err := s.archiveStore.List(c.Request.Context(), q)
		if err != nil {
			archiveError(c, err)
			return
		}
		c.JSON(http.StatusOK, page)
	}
}
func (s *Server) snapshotGet(kind string, instance bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !s.authorizeArchive(c) {
			return
		}
		for key := range c.Request.URL.Query() {
			if key != "scope" {
				archiveError(c, archive.ErrInvalid)
				return
			}
		}
		q, ok := s.snapshotQuery(c, kind)
		if !ok {
			return
		}
		ref := archive.Ref{Kind: kind, Namespace: c.Param("namespace"), Name: c.Param("name")}
		if instance {
			ref.UID = c.Param("uid")
		}
		item, err := s.archiveStore.Get(c.Request.Context(), archive.Lookup{Scope: q.Scope, Ref: ref})
		if err != nil {
			archiveError(c, err)
			return
		}
		c.JSON(http.StatusOK, item)
	}
}
func (s *Server) snapshotTags(c *gin.Context) {
	if !s.authorizeArchive(c) {
		return
	}
	q, ok := s.snapshotQuery(c, "jobs")
	if !ok {
		return
	}
	items, err := s.archiveStore.Tags(c.Request.Context(), q)
	if err != nil {
		archiveError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}
func (s *Server) snapshotDeleteJob(c *gin.Context) {
	if !s.authorizeArchive(c) {
		return
	}
	var req archiveapi.DeleteJobRequest
	if archiveapi.DecodeRequest(c.Writer, c.Request, &req) != nil {
		archiveError(c, archive.ErrInvalid)
		return
	}
	if err := s.archiveStore.DeleteJobSnapshot(c.Request.Context(), req, c.Param("name")); err != nil {
		archiveError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) snapshotRestore(c *gin.Context) {
	if !s.authorizeArchive(c) {
		return
	}
	var req archiveapi.RestoreRequest
	if archiveapi.DecodeRequest(c.Writer, c.Request, &req) != nil {
		archiveError(c, archive.ErrInvalid)
		return
	}
	job, err := s.archiveStore.RestoreJob(c.Request.Context(), req, c.Param("name"), archive.NewJobClient(s.rlarkClient))
	if err != nil {
		archiveError(c, err)
		return
	}
	c.JSON(http.StatusOK, job)
}
