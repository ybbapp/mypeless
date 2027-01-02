package mobiledeploy

import (
	"bytes"
	"crypto"
	_ "crypto/sha1"
	_ "crypto/sha256"
	_ "crypto/sha512"
	"crypto/x509"
	"crypto/x509/pkix"
	_ "embed"
	"encoding/asn1"
	"math/big"
	"strings"
	"time"
)

//go:embed apple_profile_roots.pem
var appleProfileRootsPEM []byte

var appleProfileRoots = func() *x509.CertPool {
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(appleProfileRootsPEM)
	return roots
}()

var (
	oidCMSData          = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidCMSSigned        = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}
	oidCMSContentType   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 3}
	oidCMSMessageDigest = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 4}
)

type cmsContent struct {
	Type asn1.ObjectIdentifier
	Body asn1.RawValue `asn1:"explicit,tag:0"`
}

type cmsSignedData struct {
	Version      int
	Digests      []pkix.AlgorithmIdentifier `asn1:"set"`
	Content      cmsContent
	Certificates asn1.RawValue `asn1:"optional,tag:0"`
	CRLs         asn1.RawValue `asn1:"optional,tag:1"`
	Signers      []cmsSigner   `asn1:"set"`
}

type cmsSigner struct {
	Version    int
	Identity   asn1.RawValue
	Digest     pkix.AlgorithmIdentifier
	Attributes asn1.RawValue `asn1:"optional,tag:0"`
	Algorithm  pkix.AlgorithmIdentifier
	Signature  []byte
	Unsigned   asn1.RawValue `asn1:"optional,tag:1"`
}

type cmsIssuerSerial struct {
	Issuer asn1.RawValue
	Serial *big.Int
}

type cmsAttribute struct {
	Type   asn1.ObjectIdentifier
	Values []asn1.RawValue `asn1:"set"`
}

func fromDER(data []byte, out any) bool {
	rest, err := asn1.Unmarshal(data, out)
	return err == nil && len(rest) == 0
}

func provisionCMS(data []byte, now time.Time) (dict, []*x509.Certificate, error) {
	return verifyProvisionCMS(data, appleProfileRoots, now)
}

func verifyProvisionCMS(data []byte, roots *x509.CertPool, now time.Time) (dict, []*x509.Certificate, error) {
	var envelope cmsContent
	var signed cmsSignedData
	var content []byte
	if len(data) > maxPlist || roots == nil || !fromDER(data, &envelope) || !envelope.Type.Equal(oidCMSSigned) || !fromDER(envelope.Body.Bytes, &signed) || !signed.Content.Type.Equal(oidCMSData) || !fromDER(signed.Content.Body.Bytes, &content) || len(signed.Signers) != 1 {
		return nil, nil, ErrIdentity
	}
	var certs []*x509.Certificate
	intermediates := x509.NewCertPool()
	for raw := signed.Certificates.Bytes; len(raw) != 0; {
		var value asn1.RawValue
		rest, err := asn1.Unmarshal(raw, &value)
		if err != nil || len(certs) == 32 {
			return nil, nil, ErrIdentity
		}
		cert, err := x509.ParseCertificate(value.FullBytes)
		if err != nil {
			return nil, nil, ErrIdentity
		}
		certs = append(certs, cert)
		intermediates.AddCert(cert)
		raw = rest
	}
	signer := signed.Signers[0]
	var leaf *x509.Certificate
	for _, cert := range certs {
		if signer.matches(cert) {
			if leaf != nil {
				return nil, nil, ErrIdentity
			}
			leaf = cert
		}
	}
	if leaf == nil || leaf.IsCA || leaf.KeyUsage != 0 && leaf.KeyUsage&x509.KeyUsageDigitalSignature == 0 || !strings.HasPrefix(leaf.Subject.CommonName, "Apple iPhone OS Provisioning Profile Signing") {
		return nil, nil, ErrIdentity
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, CurrentTime: now, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
		return nil, nil, ErrIdentity
	}
	listed := false
	for _, digest := range signed.Digests {
		listed = listed || digest.Algorithm.Equal(signer.Digest.Algorithm)
	}
	hash, algo := signer.algorithms()
	if !listed || algo == x509.UnknownSignatureAlgorithm || !hash.Available() {
		return nil, nil, ErrIdentity
	}
	payload, ok := signer.signedBytes(content, hash)
	if !ok || leaf.CheckSignature(algo, payload, signer.Signature) != nil {
		return nil, nil, ErrIdentity
	}
	decoded, err := plist(content)
	return decoded, certs, err
}

func (s cmsSigner) matches(cert *x509.Certificate) bool {
	if s.Version == 3 && s.Identity.Class == asn1.ClassContextSpecific && s.Identity.Tag == 0 && !s.Identity.IsCompound {
		return len(cert.SubjectKeyId) != 0 && bytes.Equal(s.Identity.Bytes, cert.SubjectKeyId)
	}
	var identity cmsIssuerSerial
	return s.Version == 1 && fromDER(s.Identity.FullBytes, &identity) && identity.Serial != nil && cert.SerialNumber.Cmp(identity.Serial) == 0 && bytes.Equal(cert.RawIssuer, identity.Issuer.FullBytes)
}

func (s cmsSigner) algorithms() (crypto.Hash, x509.SignatureAlgorithm) {
	var hash crypto.Hash
	var rsa, ec x509.SignatureAlgorithm
	var rsaOID, ecOID string
	switch s.Digest.Algorithm.String() {
	case "1.3.14.3.2.26":
		hash, rsa, ec, rsaOID, ecOID = crypto.SHA1, x509.SHA1WithRSA, x509.ECDSAWithSHA1, "5", "1"
	case "2.16.840.1.101.3.4.2.1":
		hash, rsa, ec, rsaOID, ecOID = crypto.SHA256, x509.SHA256WithRSA, x509.ECDSAWithSHA256, "11", "3.2"
	case "2.16.840.1.101.3.4.2.2":
		hash, rsa, ec, rsaOID, ecOID = crypto.SHA384, x509.SHA384WithRSA, x509.ECDSAWithSHA384, "12", "3.3"
	case "2.16.840.1.101.3.4.2.3":
		hash, rsa, ec, rsaOID, ecOID = crypto.SHA512, x509.SHA512WithRSA, x509.ECDSAWithSHA512, "13", "3.4"
	default:
		return 0, x509.UnknownSignatureAlgorithm
	}
	switch s.Algorithm.Algorithm.String() {
	case "1.2.840.113549.1.1.1", "1.2.840.113549.1.1." + rsaOID:
		return hash, rsa
	case "1.2.840.10045.4." + ecOID:
		return hash, ec
	}
	return 0, x509.UnknownSignatureAlgorithm
}

func (s cmsSigner) signedBytes(content []byte, hash crypto.Hash) ([]byte, bool) {
	if len(s.Attributes.FullBytes) == 0 {
		return content, true
	}
	if !s.Attributes.IsCompound {
		return nil, false
	}
	attributes := bytes.Clone(s.Attributes.FullBytes)
	attributes[0] = 0x31
	var parsed []cmsAttribute
	rest, err := asn1.UnmarshalWithParams(attributes, &parsed, "set")
	if err != nil || len(rest) != 0 {
		return nil, false
	}
	var foundType, foundDigest bool
	for _, attr := range parsed {
		switch {
		case attr.Type.Equal(oidCMSContentType):
			var oid asn1.ObjectIdentifier
			if foundType || len(attr.Values) != 1 || !fromDER(attr.Values[0].FullBytes, &oid) || !oid.Equal(oidCMSData) {
				return nil, false
			}
			foundType = true
		case attr.Type.Equal(oidCMSMessageDigest):
			h := hash.New()
			h.Write(content)
			var digest []byte
			if foundDigest || len(attr.Values) != 1 || !fromDER(attr.Values[0].FullBytes, &digest) || !bytes.Equal(digest, h.Sum(nil)) {
				return nil, false
			}
			foundDigest = true
		}
	}
	return attributes, foundType && foundDigest
}
