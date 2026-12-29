package httpx

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// mtlsTestCA makes a self-signed CA certificate for the local mTLS fixtures.
func mtlsTestCA(t *testing.T, commonName string) (cert *x509.Certificate, key *ecdsa.PrivateKey, certPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err = x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

// mtlsIssueClient makes a client certificate that the given CA signs.
func mtlsIssueClient(t *testing.T, ca *x509.Certificate, caKey *ecdsa.PrivateKey, commonName string) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	)
	if err != nil {
		t.Fatal(err)
	}
	return pair
}

// mtlsFixture starts a local HTTPS server that requires a client certificate
// that the given CA signs. It answers every GET with a small body.
func mtlsFixture(t *testing.T, clientCAPEM []byte) *httptest.Server {
	t.Helper()
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(clientCAPEM) {
		t.Fatal("client CA PEM did not parse")
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_, _ = io.WriteString(w, "mtls-ok")
	}))
	server.TLS = &tls.Config{
		ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs:  pool,
		MinVersion: tls.VersionTLS12,
	}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

// mtlsServerRoots gives a pool that trusts the certificate of the test server.
func mtlsServerRoots(t *testing.T, server *httptest.Server) *x509.CertPool {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(server.Certificate())
	return pool
}

// mtlsGet sends one GET through a locked client and returns the outcome.
func mtlsGet(t *testing.T, opts Options, url string) (int, string, error) {
	t.Helper()
	client := NewLockedClient(opts)
	if err := client.RegisterDestination("mtls", url); err != nil {
		t.Fatal(err)
	}
	resp, body, err := client.Get(context.Background(), "mtls", "/", nil)
	if resp != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return 0, "", err
	}
	return resp.StatusCode, string(body), nil
}

// TestLockedClientMtlsPermittedRead proves that a client certificate that the
// server trusts gives a permitted read.
func TestLockedClientMtlsPermittedRead(t *testing.T) {
	ca, caKey, caPEM := mtlsTestCA(t, "mtls-test-ca")
	server := mtlsFixture(t, caPEM)
	client := mtlsIssueClient(t, ca, caKey, "mtls-test-client")
	status, body, err := mtlsGet(t, Options{
		Timeout:      5 * time.Second,
		RootCAs:      mtlsServerRoots(t, server),
		Certificates: []tls.Certificate{client},
	}, server.URL)
	if err != nil {
		t.Fatalf("permitted mTLS read failed: %v", err)
	}
	if status != http.StatusOK || body != "mtls-ok" {
		t.Fatalf("status=%d body=%q", status, body)
	}
}

// TestLockedClientMtlsMissingCertRejected proves that the server rejects a
// read without a client certificate.
func TestLockedClientMtlsMissingCertRejected(t *testing.T) {
	_, _, caPEM := mtlsTestCA(t, "mtls-test-ca")
	server := mtlsFixture(t, caPEM)
	_, _, err := mtlsGet(t, Options{
		Timeout: 5 * time.Second,
		RootCAs: mtlsServerRoots(t, server),
	}, server.URL)
	if err == nil {
		t.Fatal("a read without a client certificate was accepted")
	}
}

// TestLockedClientMtlsUntrustedCertRejected proves that the server rejects a
// client certificate that a different CA signed.
func TestLockedClientMtlsUntrustedCertRejected(t *testing.T) {
	_, _, caPEM := mtlsTestCA(t, "mtls-test-ca")
	rogue, rogueKey, _ := mtlsTestCA(t, "mtls-rogue-ca")
	server := mtlsFixture(t, caPEM)
	untrusted := mtlsIssueClient(t, rogue, rogueKey, "mtls-rogue-client")
	_, _, err := mtlsGet(t, Options{
		Timeout:      5 * time.Second,
		RootCAs:      mtlsServerRoots(t, server),
		Certificates: []tls.Certificate{untrusted},
	}, server.URL)
	if err == nil {
		t.Fatal("a read with an untrusted client certificate was accepted")
	}
}

// TestLockedClientMtlsServerVerificationActive proves that a client
// certificate does not deactivate the verification of the server certificate.
func TestLockedClientMtlsServerVerificationActive(t *testing.T) {
	ca, caKey, caPEM := mtlsTestCA(t, "mtls-test-ca")
	server := mtlsFixture(t, caPEM)
	client := mtlsIssueClient(t, ca, caKey, "mtls-test-client")
	_, _, err := mtlsGet(t, Options{
		Timeout:      5 * time.Second,
		RootCAs:      x509.NewCertPool(), // The server certificate is not trusted.
		Certificates: []tls.Certificate{client},
	}, server.URL)
	if err == nil {
		t.Fatal("an untrusted server certificate was accepted with mTLS active")
	}
}
