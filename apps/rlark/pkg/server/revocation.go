package server

import (
	"context"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

type revocationStore interface {
	IsCertificateRevoked(context.Context, string, string, string) (bool, error)
	AddRevokedCertificate(context.Context, *db.RevokedCertificateModel) error
}
