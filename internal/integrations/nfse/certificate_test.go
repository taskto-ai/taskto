package nfse

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"math/big"
	"testing"
	"time"

	pkcs12 "software.sslmate.com/src/go-pkcs12"
)

func TestOpenCertificate(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	caKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	caTemplate := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Synthetic CA"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	makeBundle := func(bits, tag int, cnpj string, before, after time.Time) []byte {
		t.Helper()
		key, err := rsa.GenerateKey(rand.Reader, bits)
		if err != nil {
			t.Fatal(err)
		}
		oid, _ := asn1.Marshal(cnpjOID)
		value, err := asn1.Marshal(asn1.RawValue{Tag: tag, Bytes: []byte(cnpj)})
		if err != nil {
			t.Fatal(err)
		}
		wrapped, _ := asn1.Marshal(asn1.RawValue{Class: 2, Tag: 0, IsCompound: true, Bytes: value})
		other, _ := asn1.Marshal(asn1.RawValue{Class: 2, Tag: 0, IsCompound: true, Bytes: append(oid, wrapped...)})
		san, _ := asn1.Marshal(asn1.RawValue{Tag: 16, IsCompound: true, Bytes: other})
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: before, NotAfter: after, ExtraExtensions: []pkix.Extension{{Id: sanOID, Value: san}}}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		pfx, err := pkcs12.Modern.Encode(key, leaf, []*x509.Certificate{ca}, "password")
		if err != nil {
			t.Fatal(err)
		}
		return pfx
	}
	good := makeBundle(2048, asn1.TagPrintableString, "11222333000181", now.Add(-time.Minute), now.Add(time.Minute))
	octets := makeBundle(2048, asn1.TagOctetString, "11222333000181", now.Add(-time.Minute), now.Add(time.Minute))
	alphanumeric := makeBundle(2048, asn1.TagPrintableString, "12ABC34501DE35", now.Add(-time.Minute), now.Add(time.Minute))
	weak := makeBundle(1024, asn1.TagPrintableString, "11222333000181", now.Add(-time.Minute), now.Add(time.Minute))
	expired := makeBundle(2048, asn1.TagPrintableString, "11222333000181", now.Add(-time.Hour), now.Add(-time.Minute))
	noCNPJ := makeBundle(2048, asn1.TagPrintableString, "12345678901", now.Add(-time.Minute), now.Add(time.Minute))
	tests := []struct {
		name           string
		bundle         []byte
		password, cnpj string
		roots          *x509.CertPool
		want           error
	}{
		{"valid", good, "password", "11222333000181", roots, nil},
		{"octet string", octets, "password", "11222333000181", roots, nil},
		{"alphanumeric", alphanumeric, "password", "12ABC34501DE35", roots, nil},
		{"wrong password", good, "wrong", "11222333000181", roots, ErrCertificateFormat},
		{"weak key", weak, "password", "11222333000181", roots, ErrCertificateKey},
		{"expired", expired, "password", "11222333000181", roots, ErrCertificateValidity},
		{"untrusted", good, "password", "11222333000181", x509.NewCertPool(), ErrCertificateChain},
		{"no roots", good, "password", "11222333000181", nil, ErrCertificateChain},
		{"mismatch", good, "password", "11444777000161", roots, ErrCertificateCNPJ},
		{"not a CNPJ", noCNPJ, "password", "11222333000181", roots, ErrCertificateCNPJ},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := OpenCertificate(tt.bundle, tt.password, tt.cnpj, tt.roots, now)
			if !errors.Is(err, tt.want) {
				t.Fatalf("error = %v, want %v", err, tt.want)
			}
			if tt.want == nil && (got == nil || got.CNPJ != tt.cnpj) {
				t.Fatal("missing identity")
			}
			if tt.want != nil && got != nil {
				t.Fatal("returned identity on failure")
			}
		})
	}
}

func TestValidCNPJ(t *testing.T) {
	for _, tc := range []struct {
		s     string
		valid bool
	}{
		{"11222333000181", true},
		{"11444777000161", true},
		{"12ABC34501DE35", true},
		{"12ABC34501DE36", false},
		{"12ABC34501DEA5", false},
		{"12aBC34501DE35", false},
		{"11222333000182", false},
		{"00000000000000", false},
		{"11.222.333/0001-81", false},
		{"1122233300018x", false},
	} {
		if validCNPJ(tc.s) != tc.valid {
			t.Errorf("validCNPJ(%q) = %v", tc.s, !tc.valid)
		}
	}
}
