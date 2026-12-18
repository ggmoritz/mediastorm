package fakeplextv

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

type authority struct {
	cert *x509.Certificate
	key  *rsa.PrivateKey
	pem  []byte
}

func newAuthority() (*authority, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	t := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "plexlab test CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &authority{cert: cert, key: key, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}, nil
}

// subject is the exact name the certificate request has to carry.
func (d *device) subject() ([]byte, error) {
	name := pkix.Name{CommonName: "*." + d.hash + ".plex.direct"}
	return asn1Name(name)
}

func asn1Name(n pkix.Name) ([]byte, error) {
	// A throwaway request is the simplest way to the encoded name.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: n}, key)
	if err != nil {
		return nil, err
	}
	r, err := x509.ParseCertificateRequest(der)
	if err != nil {
		return nil, err
	}
	return r.RawSubject, nil
}

func (s *Server) own(w http.ResponseWriter, r *http.Request, d *device) bool {
	if d == nil || d.ident != r.PathValue("id") {
		apiError(w, r, http.StatusForbidden, 1080, "Needs the server's own token")
		return false
	}
	return true
}

func (s *Server) certSubject(w http.ResponseWriter, r *http.Request, _ *User, d *device) {
	if !s.own(w, r, d) {
		return
	}
	if !strings.Contains(r.Header.Get("Accept"), "xml") {
		apiError(w, r, http.StatusNotAcceptable, 1006, "Only XML")
		return
	}
	sub, err := d.subject()
	if err != nil {
		apiError(w, r, http.StatusInternalServerError, 0, err.Error())
		return
	}
	writeXML(w, fmt.Sprintf(`<subject commonName="*.%s.plex.direct" subject="%s"/>`, d.hash, base64.StdEncoding.EncodeToString(sub)))
}

func (s *Server) certCSR(w http.ResponseWriter, r *http.Request, _ *User, d *device) {
	if !s.own(w, r, d) {
		return
	}
	bad := func(msg string) { apiError(w, r, http.StatusUnprocessableEntity, 1008, msg) }
	if since := time.Since(d.csrAt); !d.csrAt.IsZero() && since < s.CSRLimit {
		apiError(w, r, http.StatusTooManyRequests, 1003, "Too many certificate requests")
		return
	}
	d.csrAt = time.Now() // a rejected request counts as well
	kind, p, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/form-data" {
		bad("Blank CSR")
		return
	}
	part, err := multipart.NewReader(r.Body, p["boundary"]).NextPart()
	if err != nil || part.FormName() != "file" || part.FileName() != "" || part.Header.Get("Content-Type") != "application/x-pem-file" {
		bad("Blank CSR")
		return
	}
	b, _ := io.ReadAll(part)
	block, _ := pem.Decode(b)
	if block == nil || block.Type != "NEW CERTIFICATE REQUEST" {
		bad("Blank CSR")
		return
	}
	req, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || req.CheckSignature() != nil {
		bad("Invalid CSR")
		return
	}
	want, err := d.subject()
	if err != nil || !bytes.Equal(req.RawSubject, want) || len(req.Extensions) > 0 || len(req.DNSNames) > 0 {
		bad("CSR subject does not match")
		return
	}
	d.cert, err = s.ca.issue("*."+d.hash+".plex.direct", req.PublicKey)
	if err != nil {
		bad(err.Error())
	}
}

// issue signs a certificate and returns it with the authority's.
func (a *authority) issue(name string, key any) ([]byte, error) {
	t := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(0, 3, 0), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, t, a.cert, key, a.key)
	if err != nil {
		return nil, err
	}
	return append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), a.pem...), nil
}

// labHash is the fixed plex.direct name of a server listed by a test hook, so
// that it survives a reset.
func labHash(machine string) string {
	h := sha256.Sum256([]byte(machine))
	return hex.EncodeToString(h[:16])
}

// labCertificate hands out key and certificate for a server that cannot
// request its own (the unclaimed reference behind the lab's proxy).
func (s *Server) labCertificate(w http.ResponseWriter, r *http.Request) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cert, err := s.ca.issue("*."+labHash(r.URL.Query().Get("machine"))+".plex.direct", &key.PublicKey)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	pem.Encode(w, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	w.Write(cert)
}

func (s *Server) certDownload(w http.ResponseWriter, r *http.Request, _ *User, d *device) {
	if !s.own(w, r, d) {
		return
	}
	if d.cert == nil || time.Since(d.csrAt) < 300*time.Millisecond { // signing takes a moment
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/x-pem-file")
	w.Write(d.cert)
}
