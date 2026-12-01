// Package nfse contains the building blocks for the national NFS-e integration.
package nfse

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"time"

	pkcs12 "software.sslmate.com/src/go-pkcs12"
)

var (
	ErrCertificateFormat   = errors.New("invalid certificate bundle or password")
	ErrCertificateKey      = errors.New("certificate requires an RSA key of at least 2048 bits")
	ErrCertificateValidity = errors.New("certificate is not currently valid")
	ErrCertificateChain    = errors.New("certificate chain is not trusted")
	ErrCertificateCNPJ     = errors.New("certificate CNPJ does not match")
)

var sanOID = asn1.ObjectIdentifier{2, 5, 29, 17}
var cnpjOID = asn1.ObjectIdentifier{2, 16, 76, 1, 3, 3}

// Certificate is an in-memory validated A1 identity. Never persist or log its key.
type Certificate struct {
	Leaf  *x509.Certificate
	Key   *rsa.PrivateKey
	Chain []*x509.Certificate
	CNPJ  string
}

// OpenCertificate validates a PKCS#12 identity against the supplied trust anchors.
// Callers must supply independently authenticated ICP-Brasil roots; system roots are
// not a substitute. A nil or empty pool never trusts a chain.
func OpenCertificate(pfx []byte, password, cnpj string, roots *x509.CertPool, now time.Time) (*Certificate, error) {
	if len(pfx) == 0 || len(pfx) > 20*1024 || len(password) == 0 || len(password) > 128 {
		return nil, ErrCertificateFormat
	}
	key, leaf, chain, err := pkcs12.DecodeChain(pfx, password)
	if err != nil || leaf == nil {
		return nil, ErrCertificateFormat
	}
	rsaKey, ok := key.(*rsa.PrivateKey)
	pub, pubOK := leaf.PublicKey.(*rsa.PublicKey)
	if !ok || !pubOK || rsaKey.N.BitLen() < 2048 || rsaKey.Validate() != nil || rsaKey.PublicKey.N.Cmp(pub.N) != 0 || rsaKey.PublicKey.E != pub.E {
		return nil, ErrCertificateKey
	}
	if now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
		return nil, ErrCertificateValidity
	}
	if roots == nil {
		return nil, ErrCertificateChain
	}
	intermediates := x509.NewCertPool()
	for _, cert := range chain {
		intermediates.AddCert(cert)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
		return nil, ErrCertificateChain
	}
	found, ok := certificateCNPJ(leaf)
	if !ok || !validCNPJ(cnpj) || found != cnpj {
		return nil, ErrCertificateCNPJ
	}
	return &Certificate{Leaf: leaf, Key: rsaKey, Chain: chain, CNPJ: found}, nil
}

// certificateCNPJ reads only the ICP-Brasil CNPJ otherName in subjectAltName.
// Reject ambiguous or malformed encodings rather than guessing from the subject.
func certificateCNPJ(cert *x509.Certificate) (string, bool) {
	var result string
	for _, ext := range cert.Extensions {
		if !ext.Id.Equal(sanOID) {
			continue
		}
		var sequence asn1.RawValue
		rest, err := asn1.Unmarshal(ext.Value, &sequence)
		if err != nil || len(rest) != 0 || sequence.Class != 0 || sequence.Tag != 16 || !sequence.IsCompound {
			return "", false
		}
		data := sequence.Bytes
		for len(data) > 0 {
			var name asn1.RawValue
			data, err = asn1.Unmarshal(data, &name)
			if err != nil {
				return "", false
			}
			if name.Class != 2 || name.Tag != 0 || !name.IsCompound {
				continue
			}
			var oid asn1.ObjectIdentifier
			remaining, err := asn1.Unmarshal(name.Bytes, &oid)
			if err != nil {
				return "", false
			}
			if !oid.Equal(cnpjOID) {
				continue
			}
			var wrapped asn1.RawValue
			remaining, err = asn1.Unmarshal(remaining, &wrapped)
			if err != nil || len(remaining) != 0 || wrapped.Class != 2 || wrapped.Tag != 0 || !wrapped.IsCompound {
				return "", false
			}
			var value string
			remaining, err = asn1.Unmarshal(wrapped.Bytes, &value)
			if err != nil || len(remaining) != 0 || result != "" || !validCNPJ(value) {
				return "", false
			}
			result = value
		}
	}
	return result, result != ""
}

func validCNPJ(s string) bool {
	if len(s) != 14 {
		return false
	}
	same := true
	for i := range s {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
		if s[i] != s[0] {
			same = false
		}
	}
	if same {
		return false
	}
	for n := 12; n <= 13; n++ {
		sum, weight := 0, 2
		for i := n - 1; i >= 0; i-- {
			sum += int(s[i]-'0') * weight
			weight++
			if weight > 9 {
				weight = 2
			}
		}
		digit := 11 - sum%11
		if digit >= 10 {
			digit = 0
		}
		if int(s[n]-'0') != digit {
			return false
		}
	}
	return true
}
