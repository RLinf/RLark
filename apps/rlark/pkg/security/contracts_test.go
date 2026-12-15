package security

import "testing"

func TestCertificateProfilesAndRevocationMatch(t *testing.T) {
	for _, req := range []CertificateIssue{{Profile: "agent"}, {Profile: "admin", Agent: &AgentCertificate{ClusterID: "c"}}, {Profile: "domain", Agent: &AgentCertificate{ClusterID: "c"}}, {Profile: "unknown"}} {
		if req.Validate() == nil {
			t.Fatalf("accepted profile: %#v", req)
		}
	}
	if (CertificateIssue{Profile: "agent", Agent: &AgentCertificate{ClusterID: "c"}}).Validate() != nil {
		t.Fatal("valid profile rejected")
	}
	for _, match := range []SubjectMatch{{}, {Mode: "exact"}, {Mode: "any", SubjectKeyID: "key"}, {Mode: "unknown"}} {
		if (CertificateRevocation{Certificate: CertificateRef{Type: "x509", SerialNumber: "12"}, SubjectMatch: match}).Validate() == nil {
			t.Fatal("ambiguous revocation accepted")
		}
	}
	for _, match := range []SubjectMatch{{Mode: "any"}, {Mode: "exact", SubjectKeyID: "key"}} {
		if (CertificateRevocation{Certificate: CertificateRef{Type: "ssh", SerialNumber: "12"}, SubjectMatch: match}).Validate() != nil {
			t.Fatal("explicit match rejected")
		}
	}
}
