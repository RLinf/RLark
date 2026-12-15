package cert

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
)

var metaX509OID = []int{1, 3, 6, 1, 4, 1, 99999, 32}
var identityX509OID = []int{1, 3, 6, 1, 4, 1, 99999, 33}

// SetX509CertMeta sets the x509CertMeta.
func SetX509CertMeta(template *x509.Certificate, meta map[string]string) {
	if template == nil {
		return
	}
	metaBytes, _ := json.Marshal(meta)
	template.ExtraExtensions = append(template.ExtraExtensions, pkix.Extension{
		Id:       metaX509OID,
		Critical: false,
		Value:    metaBytes,
	})
}

// GetX509CertMeta returns the x509CertMeta.
func GetX509CertMeta(cert *x509.Certificate) (map[string]string, bool) {
	if cert == nil {
		return nil, false
	}
	var identityData []byte
	found := false
	for _, extensions := range [][]pkix.Extension{cert.Extensions, cert.ExtraExtensions} {
		for _, ext := range extensions {
			if !ext.Id.Equal(identityX509OID) {
				continue
			}
			if found {
				return nil, false
			}
			found = true
			identityData = ext.Value
		}
	}
	if found {
		meta, ok := decodeIdentity(identityData)
		if !ok || meta["cert-role"] == "domain" || meta["cert-role"] == "ssh-guest" {
			return nil, false
		}
		return meta, true
	}
	// 创建证书时，会将 Meta 存于 ExtraExtensions 中，但是证书经过 TLS 握手后，
	// Meta 可能会出现在 Extensions 中，因此需要同时检查两个字段
	for _, ext := range cert.Extensions {
		if ext.Id.Equal(metaX509OID) {
			var meta map[string]string
			if err := json.Unmarshal(ext.Value, &meta); err != nil {
				return nil, false
			}
			return meta, true
		}
	}
	for _, ext := range cert.ExtraExtensions {
		if ext.Id.Equal(metaX509OID) {
			var meta map[string]string
			if err := json.Unmarshal(ext.Value, &meta); err != nil {
				return nil, false
			}
			return meta, true
		}
	}
	return nil, false
}
