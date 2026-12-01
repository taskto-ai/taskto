package integrations

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/asn1"
	"math/big"
	"testing"
	"time"

	pkcs12 "software.sslmate.com/src/go-pkcs12"
)

func syntheticNFSE(t *testing.T, password string) ([]byte, *x509.CertPool) {
	t.Helper()
	now := time.Now()
	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	caTemplate := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	oid, _ := asn1.Marshal(asn1.ObjectIdentifier{2, 16, 76, 1, 3, 3})
	value, _ := asn1.Marshal(asn1.RawValue{Tag: asn1.TagPrintableString, Bytes: []byte("11222333000181")})
	wrapped, _ := asn1.Marshal(asn1.RawValue{Class: 2, Tag: 0, IsCompound: true, Bytes: value})
	other, _ := asn1.Marshal(asn1.RawValue{Class: 2, Tag: 0, IsCompound: true, Bytes: append(oid, wrapped...)})
	san, _ := asn1.Marshal(asn1.RawValue{Tag: 16, IsCompound: true, Bytes: other})
	leafDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), ExtraExtensions: []pkix.Extension{{Id: asn1.ObjectIdentifier{2, 5, 29, 17}, Value: san}}}, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := pkcs12.Modern.Encode(key, leaf, []*x509.Certificate{ca}, password)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	return bundle, roots
}

func TestNFSECustody(t *testing.T) {
	e := newEnv(t, "")
	owner, ws := e.setup()
	a := e.create(owner, ws, stripeBody("a"))
	b := e.create(owner, ws, stripeBody("b"))
	ctx := context.Background()
	ref := func(id int64) sealRef {
		var p string
		if err := e.db.QueryRow(`SELECT public_id FROM integrations WHERE id = ?`, id).Scan(&p); err != nil {
			t.Fatal(err)
		}
		return sealRef{workspace: ws, id: id, publicID: p}
	}
	ar, br := ref(a.ID), ref(b.ID)
	bundle, roots := syntheticNFSE(t, "first password")
	save := func(r sealRef, pfx []byte, pass string) error {
		return e.store.tx(ctx, func(tx *sql.Tx) error {
			return e.store.saveNFSECertificate(ctx, tx, r, pfx, pass, "11222333000181", roots)
		})
	}
	open := func(r sealRef) error {
		return e.store.read(ctx, func(tx *sql.Tx) error {
			_, err := e.store.openNFSECertificate(ctx, tx, r, "11222333000181", roots)
			return err
		})
	}
	if err := save(ar, bundle, "first password"); err != nil {
		t.Fatal(err)
	}
	stale := ar
	stale.publicID = br.publicID
	if err := save(stale, bundle, "first password"); err == nil {
		t.Fatal("different public identity replaced the certificate")
	}
	if err := open(ar); err != nil {
		t.Fatal(err)
	}
	var sealed, sealedPassword []byte
	if err := e.db.QueryRow(`SELECT bundle, password FROM integration_nfse_custody WHERE integration_id = ?`, a.ID).Scan(&sealed, &sealedPassword); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, bundle) || bytes.Contains(sealedPassword, []byte("first password")) {
		t.Fatal("plaintext stored")
	}
	if err := save(ar, nil, "first password"); err == nil {
		t.Fatal("missing bundle accepted")
	}
	if err := save(ar, bundle, ""); err == nil {
		t.Fatal("missing password accepted")
	}
	if err := save(ar, bundle, "wrong"); err == nil {
		t.Fatal("partial update accepted")
	}
	if err := open(ar); err != nil {
		t.Fatal(err)
	}
	rotated, roots2 := syntheticNFSE(t, "second password")
	roots = roots2
	if err := save(ar, rotated, "second password"); err != nil {
		t.Fatal(err)
	}
	if err := open(ar); err != nil {
		t.Fatal(err)
	}
	if err := save(br, rotated, "second password"); err != nil {
		t.Fatal(err)
	}
	if err := open(br); err != nil {
		t.Fatal(err)
	}
	if err := e.db.QueryRow(`SELECT bundle, password FROM integration_nfse_custody WHERE integration_id = ?`, a.ID).Scan(&sealed, &sealedPassword); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE integration_nfse_custody SET bundle = ?, password = ? WHERE integration_id = ?`, sealed, sealedPassword, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := open(br); err == nil {
		t.Fatal("copied certificate and password opened")
	}
	if _, err := e.db.Exec(`UPDATE integration_nfse_custody SET bundle = password WHERE integration_id = ?`, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := open(ar); err == nil {
		t.Fatal("swapped secret opened")
	}
	wrong := ar
	wrong.workspace++
	if err := open(wrong); err == nil {
		t.Fatal("wrong workspace opened")
	}
}
