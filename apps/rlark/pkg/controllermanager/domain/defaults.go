package domain

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Defaults reconciles platform and tenant networks on the elected manager.
// Its pool and tenant records belong to the Gateway extension database.
type Defaults struct {
	reader     client.Reader
	writer     client.Writer
	configPath string
	global     netip.Prefix
}

func NewDefaults(reader client.Reader, writer client.Writer, path, cidr string) (*Defaults, error) {
	prefix, err := netip.ParsePrefix(cidr)
	if err != nil || !prefix.Addr().Is4() || prefix != prefix.Masked() {
		return nil, fmt.Errorf("invalid canonical IPv4 platform domain prefix %q", cidr)
	}
	return &Defaults{reader: reader, writer: writer, configPath: path, global: prefix}, nil
}
func (*Defaults) NeedLeaderElection() bool { return true }
func (d *Defaults) Start(ctx context.Context) (runErr error) {
	database, err := db.OpenFromFileConfig(d.configPath)
	if err != nil {
		return fmt.Errorf("open tenant domain pool: %w", err)
	}
	defer func() { runErr = errors.Join(runErr, database.Close()) }()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		if err := d.sync(ctx, database.DB.DB); err != nil && ctx.Err() == nil {
			log.GetLogger().Error(err, "tenant network reconciliation pending")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

var errDefaultCIDRConflict = errors.New("built-in domain CIDR conflict")

// An invalid spec cannot allocate new addresses, but previously issued IPs
// may still be in use. Keep them occupied even if status is from an older
// generation. The Domain reconciler reports InvalidCIDR on the source object.
func occupiedRanges(domain *api.Domain) []netip.Prefix {
	if p, err := netip.ParsePrefix(domain.Spec.CIDR); err == nil {
		return []netip.Prefix{p.Masked()}
	}
	var ranges []netip.Prefix
	if p, err := netip.ParsePrefix(strings.TrimSpace(domain.Spec.CIDR)); err == nil {
		ranges = append(ranges, p.Masked())
	}
	for _, allocation := range domain.Status.IPAllocations {
		if ip, err := netip.ParseAddr(strings.TrimSpace(allocation.IP)); err == nil {
			ip = ip.Unmap()
			ranges = append(ranges, netip.PrefixFrom(ip, ip.BitLen()))
		}
	}
	return ranges
}

func (d *Defaults) sync(ctx context.Context, store *sql.DB) error {
	var result error
	if err := d.ensure(ctx, "default", "default", d.global); err != nil {
		result = fmt.Errorf("platform domain: %w", err)
		// Both the platform prefix and conflicting ranges are excluded below.
		if !errors.Is(err, errDefaultCIDRConflict) {
			return result
		}
	}
	rows, err := store.QueryContext(ctx, "SELECT id FROM tenants WHERE status='Active' ORDER BY id")
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return errors.Join(err, rows.Close())
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(ids) == 0 {
		return result
	}
	var domains api.DomainList
	if err := d.reader.List(ctx, &domains); err != nil {
		return err
	}
	// Reserve the configured platform prefix even before a new Domain is
	// visible to the reader or while its malformed spec awaits repair.
	occupied := []string{d.global.String()}
	for i := range domains.Items {
		for _, p := range occupiedRanges(&domains.Items[i]) {
			occupied = append(occupied, p.String())
		}
	}
	for _, id := range ids {
		if err := d.syncTenant(ctx, store, id, occupied); err != nil {
			result = errors.Join(result, fmt.Errorf("tenant %s: %w", id, err))
		}
	}
	return result
}

// ensure validates the full identity and CIDR of a pre-existing domain.
// An unrelated object, even one using the expected name, is never adopted.
func (d *Defaults) ensure(ctx context.Context, id, owner string, prefix netip.Prefix) error {
	var all api.DomainList
	if err := d.reader.List(ctx, &all); err != nil {
		return err
	}
	exists := false
	for i := range all.Items {
		existing := &all.Items[i]
		if existing.Name == id {
			p, err := netip.ParsePrefix(existing.Spec.CIDR)
			if err != nil {
				return fmt.Errorf("%w on %s: %w", errDefaultCIDRConflict, id, err)
			}
			if existing.Spec.ID != id || existing.Labels[tenant.IDLabel] != owner || p != prefix || existing.DeletionTimestamp != nil {
				return fmt.Errorf("conflicting built-in domain %s", id)
			}
			exists = true
			continue
		}
		for _, p := range occupiedRanges(existing) {
			if p.Overlaps(prefix) {
				return fmt.Errorf("%w: %s overlaps domain %s", errDefaultCIDRConflict, prefix, existing.Name)
			}
		}
	}
	if exists {
		return nil
	}
	domain := &api.Domain{ObjectMeta: metav1.ObjectMeta{Name: id}, Spec: api.DomainSpec{ID: id, CIDR: prefix.String()}}
	tenant.SetIdentity(domain, owner, "", "")
	if err := d.writer.Create(ctx, domain); apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("concurrent creation of %s: %w", id, err)
	} else {
		return err
	}
}

// reserve commits the CIDR before touching Kubernetes. Retrying after an
// uncertain API write always selects the same prefix for this tenant.
func reserve(ctx context.Context, store *sql.DB, id string, occupied []string) (netip.Prefix, error) {
	tx, err := store.BeginTx(ctx, nil)
	if err != nil {
		return netip.Prefix{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtext('rlark.domain-cidr-pool.v1'))"); err != nil {
		return netip.Prefix{}, err
	}
	var raw string
	err = tx.QueryRowContext(ctx, "SELECT cidr::text FROM domain_cidr_pool WHERE assigned_tenant_id=$1", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRowContext(ctx, `UPDATE domain_cidr_pool SET assigned_tenant_id=$1,assigned_at=now()
			WHERE cidr=(SELECT cidr FROM domain_cidr_pool WHERE assigned_tenant_id IS NULL AND family(cidr) = 4
				AND NOT (cidr && ANY(string_to_array($2, ',')::cidr[]))
				ORDER BY cidr LIMIT 1) RETURNING cidr::text`, id, strings.Join(occupied, ",")).Scan(&raw)
	}
	if err != nil {
		return netip.Prefix{}, err
	}
	p, err := netip.ParsePrefix(raw)
	if err != nil || !p.Addr().Is4() {
		return netip.Prefix{}, fmt.Errorf("invalid IPv4 pool prefix %q", raw)
	}
	return p, tx.Commit()
}

func (d *Defaults) syncTenant(ctx context.Context, store *sql.DB, id string, occupied []string) error {
	domainID := "dm-default-" + id
	prefix, ensureErr := reserve(ctx, store, id, occupied)
	reason := "Provisioned"
	status := metav1.ConditionTrue
	message := "The tenant network is ready."
	if ensureErr == nil {
		if prefix.Overlaps(d.global) {
			ensureErr = fmt.Errorf("CIDR %s overlaps the platform network", prefix)
		} else {
			ensureErr = d.ensure(ctx, domainID, id, prefix)
		}
	}
	if ensureErr != nil {
		status = metav1.ConditionFalse
		reason = "DomainUnavailable"
		message = "Check the domain CIDR, object identity and management API."
		if errors.Is(ensureErr, sql.ErrNoRows) {
			reason = "PoolExhausted"
			message = "Add an available IPv4 CIDR to the domain pool."
		}
	}
	condition := metav1.Condition{Type: "DefaultDomainReady", Status: status, Reason: reason, Message: message, LastTransitionTime: metav1.Now()}
	data, err := json.Marshal([]metav1.Condition{condition})
	if err != nil {
		return err
	}
	_, err = store.ExecContext(ctx, `UPDATE tenants SET
 domain_conditions=CASE WHEN domain_conditions->0->>'reason' IS DISTINCT FROM $1 THEN CAST($2 AS jsonb) ELSE domain_conditions END,
 settings=CASE WHEN $3 THEN jsonb_set(settings,'{defaultDomain}',to_jsonb(CAST($4 AS text))) ELSE settings END,
 revision=revision+1,updated_at=now()
 WHERE id=$5 AND (domain_conditions->0->>'reason' IS DISTINCT FROM $1 OR ($3 AND settings->>'defaultDomain' IS DISTINCT FROM $4))`, reason, string(data), ensureErr == nil, domainID, id)
	return errors.Join(ensureErr, err)
}
