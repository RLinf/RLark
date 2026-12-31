package db

import (
	"context"
	"time"

	"github.com/uptrace/bun"
)

// RevokedCertificateModel represents a stored model.
type RevokedCertificateModel struct {
	bun.BaseModel `bun:"table:revoked_certificates,alias:rc"`

	// The type of the revoked certificate. e.g., "x509", "ssh", etc.
	CertType string `bun:"cert_type,notnull,pk"`
	// The serial number of the revoked certificate.
	SerialNumber string `bun:"serial_number,notnull,pk"`
	// The subject key ID of the revoked certificate.
	SubjectKeyID string `bun:"subject_key_id,notnull,pk"`
	// The reason for revocation. e.g., "key compromise", "cessation of operation", etc.
	RevocationReason string `bun:"revocation_reason,notnull"`
	// The time when the certificate was revoked.
	RevokedAt time.Time `bun:"revoked_at,notnull"`
}

// RevokedCertificateStore provides access to stored entries.
type RevokedCertificateStore struct {
	db *bun.DB
}

// NewRevokedCertificateStore creates a new RevokedCertificateStore.
func NewRevokedCertificateStore(db *bun.DB) *RevokedCertificateStore {
	return &RevokedCertificateStore{db: db}
}

// AddRevokedCertificate adds the revokedCertificate.
func (s *RevokedCertificateStore) AddRevokedCertificate(ctx context.Context, cert *RevokedCertificateModel) error {
	_, err := s.db.NewInsert().
		Model(cert).
		On("CONFLICT (cert_type, serial_number, subject_key_id) DO NOTHING").
		Exec(ctx)
	return err
}

// IsCertificateRevoked reports whether certificateRevoked.
func (s *RevokedCertificateStore) IsCertificateRevoked(ctx context.Context, certType, serialNumber, subjectKeyID string) (bool, error) {
	count, err := s.db.NewSelect().
		Model((*RevokedCertificateModel)(nil)).
		Where("cert_type = ? AND serial_number = ? AND (subject_key_id = ? OR subject_key_id = '')", certType, serialNumber, subjectKeyID).
		Count(ctx)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// RevokedSubjects returns exact and serial-wide (empty subject) revocations for one page.
func (s *RevokedCertificateStore) RevokedSubjects(ctx context.Context, certType string, serials []string) (map[[2]string]bool, error) {
	var rows []RevokedCertificateModel
	err := s.db.NewSelect().Model(&rows).Column("serial_number", "subject_key_id").
		Where("cert_type = ? AND serial_number IN (?)", certType, bun.List(serials)).Scan(ctx)
	if err != nil {
		return nil, err
	}
	result := make(map[[2]string]bool, len(rows))
	for _, row := range rows {
		result[[2]string{row.SerialNumber, row.SubjectKeyID}] = true
	}
	return result, nil
}

// SSHKeyModel stores a tenant-scoped SSH credential.
type SSHKeyModel struct {
	bun.BaseModel `bun:"table:ssh_user_keys,alias:suk"`

	// The unique identifier for the SSH key.
	ID int64 `bun:"id,pk,autoincrement"`
	// TenantID is the stable business scope of this registration.
	TenantID string `bun:"tenant_id,notnull,default:'default'"`
	// LoginName is opaque to Core and maps to the existing "user" column.
	LoginName           string     `bun:"user,notnull"`
	RecordID            string     `bun:"record_id,notnull,default:''"`
	Version             string     `bun:"version,notnull,default:''"`
	ManagedBy           string     `bun:"managed_by,notnull,default:''"`
	ManagerRef          string     `bun:"manager_ref,notnull,default:''"`
	ManagerConfig       string     `bun:"manager_config,notnull,default:''"`
	AccessPolicy        string     `bun:"access_policy,notnull,default:'{}'"`
	Fingerprint         string     `bun:"fingerprint,notnull,default:''"`
	UpdatedAt           time.Time  `bun:"updated_at"`
	LastAuthenticatedAt *time.Time `bun:"last_authenticated_at"`
	LastAuthenticatedIP string     `bun:"last_authenticated_ip,notnull,default:''"`
	// The public key in OpenSSH format.
	PublicKey string `bun:"public_key,notnull"`
	// The time when the key was added.
	AddedAt time.Time `bun:"added_at,notnull"`
}
