package servercli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"

	"github.com/rlinf/rlark/apps/rlark/pkg/security"
)

// SignCommand signs the command.
func SignCommand() *cobra.Command {
	profile, clusterID := "agent", "example-client-id"
	var output string

	cmd := &cobra.Command{
		Use:   "sign",
		Short: "Sign a certificate.",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := NewClient(cmd.Context())
			if err != nil {
				return err
			}

			target := client.BuildURL("api", "core", "v1", "certificates", "issue")
			input := security.CertificateIssue{Profile: profile}
			if profile == "agent" {
				input.Agent = &security.AgentCertificate{ClusterID: clusterID}
			}
			resp, err := client.DoRequestWithObject(cmd.Context(), http.MethodPost, target, input)
			if err != nil {
				return err
			}
			defer func() { _ = resp.Body.Close() }()

			if resp.StatusCode != 200 {
				return fmt.Errorf("sign certificate failed with status: %s", resp.Status)
			}

			var result security.CertificateResult
			if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
				return fmt.Errorf("failed to decode response: %w", err)
			}

			_, _ = fmt.Fprintln(cmd.ErrOrStderr(), "Certificate signed successfully.")
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Type: %s\n", result.Type)
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Serial Number: %s\n", result.SerialNumber)
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Subject Key ID: %s\n", result.SubjectKeyID)

			if output != "" {
				certPath := filepath.Join(output, "cert.pem")
				keyPath := filepath.Join(output, "key.pem")
				if err := os.WriteFile(certPath, []byte(result.CertificatePEM), 0600); err != nil {
					return fmt.Errorf("failed to write certificate: %w", err)
				}
				if err := os.WriteFile(keyPath, []byte(result.PrivateKeyPEM), 0600); err != nil {
					return fmt.Errorf("failed to write private key: %w", err)
				}
			} else {
				fmt.Println("Certificate:")
				fmt.Println(result.CertificatePEM)
				fmt.Println("Private Key:")
				fmt.Println(result.PrivateKeyPEM)
			}

			return nil
		},
	}

	cmd.Flags().StringVarP(&profile, "role", "r", profile, "Role for the certificate (e.g. admin, peer, agent)")
	cmd.Flags().StringVarP(&clusterID, "client-id", "c", clusterID, "Client ID for agent role (optional)")
	cmd.Flags().StringVarP(&output, "output", "o", "", "Output directory for the signed certificate and key (optional)")

	return cmd
}

// RevokeCommand revokes the command.
func RevokeCommand() *cobra.Command {
	var certType, serialNumber, subjectKeyID, reason string

	cmd := &cobra.Command{
		Use:   "revoke",
		Short: "Revoke a certificate.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if certType == "" || serialNumber == "" || subjectKeyID == "" {
				return fmt.Errorf("cert-type, serial-number, and subject-key-id are required")
			}
			if !slices.Contains([]string{"x509", "ssh"}, certType) {
				return fmt.Errorf("invalid cert-type: %s", certType)
			}

			client, err := NewClient(cmd.Context())
			if err != nil {
				return err
			}

			target := client.BuildURL("api", "core", "v1", "certificates", "revocations")
			resp, err := client.DoRequestWithObject(cmd.Context(), http.MethodPost, target, security.CertificateRevocation{Certificate: security.CertificateRef{Type: certType, SerialNumber: serialNumber}, SubjectMatch: security.SubjectMatch{Mode: "exact", SubjectKeyID: subjectKeyID}, Reason: reason})
			if err != nil {
				return err
			}
			defer func() { _ = resp.Body.Close() }()

			if resp.StatusCode != 200 {
				return fmt.Errorf("revoke certificate failed with status: %s", resp.Status)
			}

			fmt.Println("Certificate revoked successfully.")
			return nil
		},
	}

	cmd.Flags().StringVarP(&certType, "cert-type", "t", "", "Certificate type (e.g. x509, ssh)")
	cmd.Flags().StringVarP(&serialNumber, "serial-number", "s", "", "Serial number of the certificate to revoke")
	cmd.Flags().StringVarP(&subjectKeyID, "subject-key-id", "k", "", "Subject key ID of the certificate to revoke")
	cmd.Flags().StringVarP(&reason, "reason", "r", "", "Reason for revoking the certificate (optional)")
	return cmd
}
