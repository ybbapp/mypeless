package mobiledeploy

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"math/big"
	"testing"
	"time"
)

type cmsTestIdentity struct {
	root, signer *x509.Certificate
	key          *ecdsa.PrivateKey
	roots        *x509.CertPool
}

func testCertificate(t *testing.T, template, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if parent == nil {
		parent, parentKey = template, key
	}
	data, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, parentKey)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(data)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key
}

func testCMSIdentity(t *testing.T, now time.Time, signerName string) cmsTestIdentity {
	t.Helper()
	template := x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test provisioning root"}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(365 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	root, rootKey := testCertificate(t, &template, nil, nil)
	template.SerialNumber = big.NewInt(2)
	template.IsCA = false
	template.KeyUsage = x509.KeyUsageDigitalSignature
	template.Subject.CommonName = signerName
	signer, key := testCertificate(t, &template, root, rootKey)
	pool := x509.NewCertPool()
	pool.AddCert(root)
	return cmsTestIdentity{root, signer, key, pool}
}

func testDER(t *testing.T, value any) []byte {
	t.Helper()
	data, err := asn1.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func testSignCMS(t *testing.T, identity cmsTestIdentity, content []byte) []byte {
	t.Helper()
	var contentType, digest asn1.RawValue
	hash := sha256.Sum256(content)
	if !fromDER(testDER(t, oidCMSData), &contentType) || !fromDER(testDER(t, hash[:]), &digest) {
		t.Fatal("test CMS attributes")
	}
	attrs := []cmsAttribute{{oidCMSContentType, []asn1.RawValue{contentType}}, {oidCMSMessageDigest, []asn1.RawValue{digest}}}
	encoded, err := asn1.MarshalWithParams(attrs, "set")
	if err != nil {
		t.Fatal(err)
	}
	digestToSign := sha256.Sum256(encoded)
	sig, err := ecdsa.SignASN1(rand.Reader, identity.key, digestToSign[:])
	if err != nil {
		t.Fatal(err)
	}
	encoded[0] = 0xa0
	digestAlgo := pkix.AlgorithmIdentifier{Algorithm: asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}}
	info := cmsSigner{Version: 1, Identity: asn1.RawValue{FullBytes: testDER(t, cmsIssuerSerial{asn1.RawValue{FullBytes: identity.signer.RawIssuer}, identity.signer.SerialNumber})}, Digest: digestAlgo, Attributes: asn1.RawValue{FullBytes: encoded}, Algorithm: pkix.AlgorithmIdentifier{Algorithm: asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 2}}, Signature: sig}
	wrap := func(b []byte) asn1.RawValue {
		return asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: b}
	}
	signed := cmsSignedData{Version: 1, Digests: []pkix.AlgorithmIdentifier{digestAlgo}, Content: cmsContent{oidCMSData, wrap(testDER(t, content))}, Certificates: wrap(identity.signer.Raw), Signers: []cmsSigner{info}}
	return testDER(t, cmsContent{oidCMSSigned, wrap(testDER(t, signed))})
}

func TestProvisionCMS(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	id := testCMSIdentity(t, now, "Apple iPhone OS Provisioning Profile Signing")
	xml := encodePlist(dict{"Name": "Test profile"})
	cms := testSignCMS(t, id, xml)
	got, certs, err := verifyProvisionCMS(cms, id.roots, now)
	if err != nil || got["Name"] != "Test profile" || len(certs) != 1 || !certs[0].Equal(id.signer) {
		t.Fatalf("bad CMS result: %v (%v)", got, err)
	}
	if _, _, err := provisionCMS(cms, now); err == nil {
		t.Fatal("trusted non-Apple root")
	}
	wrongSigner := testCMSIdentity(t, now, "Other Apple signer")
	if _, _, err := verifyProvisionCMS(testSignCMS(t, wrongSigner, xml), wrongSigner.roots, now); err == nil {
		t.Fatal("trusted wrong signer")
	}
	for _, tamper := range []int{bytes.Index(cms, []byte("Test profile")), len(cms) - 1} {
		altered := bytes.Clone(cms)
		altered[tamper] ^= 1
		if _, _, err := verifyProvisionCMS(altered, id.roots, now); err == nil {
			t.Fatal("accepted modified CMS")
		}
	}
}
