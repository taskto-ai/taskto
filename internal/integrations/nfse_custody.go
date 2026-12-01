package integrations

import (
	"context"
	"crypto/x509"
	"database/sql"

	"taskto.ai/taskto/internal/integrations/nfse"
)

// saveNFSECertificate is internal until authenticated production roots are available.
// The caller must update the integration's CNPJ in the same transaction.
func (s *Store) saveNFSECertificate(ctx context.Context, tx *sql.Tx, ref sealRef, bundle []byte, password, cnpj string, roots *x509.CertPool) error {
	if _, err := nfse.OpenCertificate(bundle, password, cnpj, roots, s.now()); err != nil {
		return err
	}
	var publicID string
	if err := tx.QueryRowContext(ctx, `SELECT public_id FROM integrations WHERE id = ? AND workspace_id = ?`, ref.id, ref.workspace).Scan(&publicID); err != nil {
		return err
	}
	if publicID != ref.publicID {
		return sql.ErrNoRows
	}
	sealedBundle, err := s.key.Seal(bundle, ref.ad("nfse_certificate"))
	if err != nil {
		return err
	}
	sealedPassword, err := s.key.Seal([]byte(password), ref.ad("nfse_certificate_password"))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO integration_nfse_custody (integration_id, bundle, password) VALUES (?, ?, ?)
 ON CONFLICT (integration_id) DO UPDATE SET bundle = excluded.bundle, password = excluded.password`, ref.id, sealedBundle, sealedPassword)
	return err
}

func (s *Store) openNFSECertificate(ctx context.Context, tx *sql.Tx, ref sealRef, cnpj string, roots *x509.CertPool) (*nfse.Certificate, error) {
	var bundle, password []byte
	err := tx.QueryRowContext(ctx, `SELECT c.bundle, c.password FROM integration_nfse_custody c JOIN integrations i ON i.id = c.integration_id WHERE i.id = ? AND i.workspace_id = ? AND i.public_id = ?`, ref.id, ref.workspace, ref.publicID).Scan(&bundle, &password)
	if err != nil {
		return nil, err
	}
	bundle, err = s.key.Open(bundle, ref.ad("nfse_certificate"))
	if err != nil {
		return nil, err
	}
	password, err = s.key.Open(password, ref.ad("nfse_certificate_password"))
	if err != nil {
		return nil, err
	}
	return nfse.OpenCertificate(bundle, string(password), cnpj, roots, s.now())
}
