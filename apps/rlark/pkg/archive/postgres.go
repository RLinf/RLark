package archive

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/uptrace/bun"
	"k8s.io/apimachinery/pkg/util/validation"
)

type Postgres struct{ DB *bun.DB }

func NewPostgres(conn *bun.DB) *Postgres { return &Postgres{DB: conn} }

type snapshotRow struct{ db.BaseResourceModel }

func table(kind, view string) (string, error) {
	switch kind {
	case "jobs", "tasks", "nodes", "workflows":
	default:
		return "", ErrInvalid
	}
	if view == "latest" {
		return "latest_" + kind, nil
	}
	if view == "instances" {
		return kind, nil
	}
	return "", ErrInvalid
}
func decode(row snapshotRow, kind string) (Snapshot, error) {
	var obj struct {
		Metadata struct {
			Name              string            `json:"name"`
			Namespace         string            `json:"namespace"`
			UID               string            `json:"uid"`
			Labels            map[string]string `json:"labels"`
			CreationTimestamp *time.Time        `json:"creationTimestamp"`
		} `json:"metadata"`
		Spec struct {
			Domain string `json:"domain"`
		} `json:"spec"`
		Status struct {
			Phase string `json:"phase"`
		} `json:"status"`
	}
	if err := json.Unmarshal(row.Raw, &obj); err != nil {
		return Snapshot{}, fmt.Errorf("decode snapshot: %w", err)
	}
	if row.Name != obj.Metadata.Name || row.Namespace != obj.Metadata.Namespace || row.UID == "" || row.UID != obj.Metadata.UID {
		return Snapshot{}, ErrConflict
	}
	id := obj.Metadata.Labels[tenant.IDLabel]
	if id == "" {
		id = tenant.DefaultID
	}
	var value any
	if err := json.Unmarshal(row.Raw, &value); err != nil {
		return Snapshot{}, err
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return Snapshot{}, err
	}
	hash := sha256.Sum256(canonical)
	return Snapshot{Ref: Ref{Kind: kind, Namespace: row.Namespace, Name: row.Name, UID: row.UID}, Tenant: id, Revision: hex.EncodeToString(hash[:]), Object: canonical, Resource: &archiveapi.ResourceObservation{Labels: obj.Metadata.Labels, ResourceCreatedAt: obj.Metadata.CreationTimestamp, Phase: obj.Status.Phase, Domain: obj.Spec.Domain}}, nil
}

func scoped(q *bun.SelectQuery, s Scope, kind string) *bun.SelectQuery {
	if !s.All {
		q = q.WhereGroup(" AND ", func(q *bun.SelectQuery) *bun.SelectQuery {
			q = q.Where(`COALESCE(NULLIF(raw->'metadata'->'labels'->>?, ''), ?) IN (?)`, tenant.IDLabel, tenant.DefaultID, bun.List(s.Tenants))
			if kind == "nodes" && len(s.SharedNodes) > 0 {
				q = q.WhereOr("name IN (?)", bun.List(s.SharedNodes))
			}
			return q
		})
	}
	return q
}
func filtered(q *bun.SelectQuery, request Query) *bun.SelectQuery {
	q = scoped(q, request.Scope, request.Kind)
	o := request.Options
	if o.Namespace != "" {
		q = q.Where("namespace = ?", o.Namespace)
	}
	for _, f := range o.FieldSelector {
		op := "="
		if f.Op == "!=" {
			op = "<>"
		}
		q = q.Where("raw #>> ? "+op+" ?", "{"+strings.ReplaceAll(f.Path, ".", ",")+"}", f.Value)
	}
	for _, f := range o.LabelSelector {
		expr := `raw->'metadata'->'labels'->>?`
		args := []any{f.Key}
		if f.Key == tenant.IDLabel {
			expr = `COALESCE(NULLIF(` + expr + `,''),?)`
			args = append(args, tenant.DefaultID)
		}
		if f.Op == "in" {
			q = q.Where(expr+" IN (?)", append(args, bun.List(strings.Split(f.Value, ",")))...)
		} else {
			op := "="
			if f.Op == "!=" {
				op = "<>"
			}
			q = q.Where(expr+" "+op+" ?", append(args, f.Value)...)
		}
	}
	groups := map[string][]string{}
	for _, f := range o.TagSelector {
		groups[f.Key] = append(groups[f.Key], f.Value)
	}
	for key, values := range groups {
		q = q.Where(`EXISTS (SELECT 1 FROM jsonb_array_elements(COALESCE(raw->'spec'->'tags','[]'::jsonb)) AS tag WHERE tag->>'key'=? AND EXISTS(SELECT 1 FROM jsonb_array_elements_text(tag->'values') AS val WHERE val IN (?)))`, key, bun.List(values))
	}
	return q
}

func (s *Postgres) List(ctx context.Context, r Query) (*Page, error) {
	if err := ValidateQuery(r); err != nil {
		return nil, err
	}
	name, _ := table(r.Kind, r.View)
	var page Page
	page.Items = []Snapshot{}
	page.Limit = r.Options.Limit
	page.Offset = r.Options.Offset
	err := s.DB.RunInTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, func(ctx context.Context, tx bun.Tx) error {
		base := func() *bun.SelectQuery {
			return filtered(tx.NewSelect().TableExpr("?", bun.Ident(name)).Where("deleted_at IS NULL"), r)
		}
		total, err := base().Count(ctx)
		if err != nil {
			return err
		}
		page.Total = total
		q := base().Column("*")
		for _, o := range r.Options.OrderBy {
			parts := strings.Fields(o)
			dir := "ASC"
			if len(parts) == 2 && parts[1] == "desc" {
				dir = "DESC"
			}
			switch parts[0] {
			case "status.phase":
				q = q.OrderExpr("raw->'status'->>'phase' " + dir)
			case "resourceCreatedAt":
				q = q.OrderExpr("(raw->'metadata'->>'creationTimestamp')::timestamptz " + dir + " NULLS LAST")
			default:
				q = q.OrderExpr("? "+dir, bun.Ident(parts[0]))
			}
		}
		if len(r.Options.OrderBy) == 0 {
			q = q.OrderExpr("created_at DESC")
		}
		q = q.OrderExpr("namespace ASC, name ASC, uid ASC").Limit(page.Limit).Offset(page.Offset)
		var rows []snapshotRow
		if err := q.Scan(ctx, &rows); err != nil {
			return err
		}
		for _, row := range rows {
			item, err := decode(row, r.Kind)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, item)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	page.HasMore = page.Offset+len(page.Items) < page.Total
	return &page, nil
}
func (s *Postgres) Get(ctx context.Context, r Lookup) (*Snapshot, error) {
	if err := r.Scope.Validate(); err != nil {
		return nil, err
	}
	if err := ValidateRef(r.Ref, r.Ref.UID != ""); err != nil {
		return nil, err
	}
	view := "latest"
	if r.Ref.UID != "" {
		view = "instances"
	}
	name, _ := table(r.Ref.Kind, view)
	q := scoped(s.DB.NewSelect().TableExpr("?", bun.Ident(name)).Column("*").Where("name=? AND deleted_at IS NULL", r.Ref.Name), r.Scope, r.Ref.Kind)
	if r.Ref.Namespace != "" || r.Ref.Kind == "jobs" || r.Ref.Kind == "workflows" {
		q = q.Where("namespace=?", r.Ref.Namespace)
	}
	if r.Ref.UID != "" {
		q = q.Where("uid=?", r.Ref.UID)
	}
	var rows []snapshotRow
	if err := q.Limit(2).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	if len(rows) != 1 {
		return nil, ErrConflict
	}
	item, err := decode(rows[0], r.Ref.Kind)
	return &item, err
}

// DeleteJobSnapshot hides only the authorized latest Job. Automatic archival
// also sets deletionTimestamp, so that field alone must never trigger deletion.
func (s *Postgres) DeleteJobSnapshot(ctx context.Context, req archiveapi.DeleteJobRequest, name string) error {
	if len(validation.IsDNS1123Subdomain(name)) != 0 || req.SourceUID == "" || req.SourceRevision == "" {
		return ErrInvalid
	}
	source, err := s.Get(ctx, Lookup{Scope: req.Scope, Ref: Ref{Kind: "jobs", Name: name}})
	if err != nil {
		return err
	}
	if source.Ref.UID != req.SourceUID || source.Revision != req.SourceRevision {
		return ErrConflict
	}
	// Fence the update against synchronization between the read and the write,
	// including a change of tenant or creator on the same UID.
	result, err := s.DB.NewUpdate().Model((*db.LatestJobModel)(nil)).
		Set("deleted_at = CURRENT_TIMESTAMP").
		Where("id = ? AND namespace = '' AND name = ? AND uid = ?", name, name, req.SourceUID).
		Where("deleted_at IS NULL AND raw = ?::jsonb", string(source.Object)).Exec(ctx)
	if err != nil {
		return fmt.Errorf("mark latest Job deleted: %w", err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check latest Job deletion: %w", err)
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

func (s *Postgres) Tags(ctx context.Context, r Query) ([]Tag, error) {
	if err := ValidateQuery(r); err != nil {
		return nil, err
	}
	if r.Kind != "jobs" {
		return nil, ErrInvalid
	}
	name, _ := table(r.Kind, r.View)
	q := filtered(s.DB.NewSelect().TableExpr("?", bun.Ident(name)).Where("deleted_at IS NULL"), r)
	// Aggregate in SQL over the entire authorized set, not the first page.
	// Multiple allowed tenants share one result; values are not grouped by tenant.
	// JSON expansion and DISTINCT can be expensive for large matching sets, and
	// the response has no value limit. List pagination does not bound this work.
	// TODO: Design tenant-specific, key-specific discovery with bounded results
	// and an indexed tag projection before treating this as a scalable catalog.
	// Output pagination alone does not eliminate the full-set aggregation cost.
	var rows []struct {
		Key   string
		Value string
	}
	err := s.DB.NewSelect().TableExpr("(?) AS records", q.Column("raw")).TableExpr(`jsonb_array_elements(COALESCE(records.raw->'spec'->'tags','[]'::jsonb)) AS tags(tag)`).TableExpr(`jsonb_array_elements_text(tag->'values') AS vals(val)`).ColumnExpr("DISTINCT tag->>'key' AS key, val AS value").Scan(ctx, &rows)
	if err != nil {
		return nil, err
	}
	values := map[string][]string{}
	for _, row := range rows {
		values[row.Key] = append(values[row.Key], row.Value)
	}
	result := []Tag{}
	for key, list := range values {
		sort.Strings(list)
		result = append(result, Tag{Key: key, Values: list})
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Key < result[j].Key })
	return result, nil
}
